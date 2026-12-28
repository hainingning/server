package svc

import (
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"net"
	"syscall"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/perfect-panel/server/internal/config"
	"github.com/perfect-panel/server/pkg/logger"
	"github.com/perfect-panel/server/pkg/orm"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
)

const (
	startupBudget  = 120 * time.Second
	attemptTimeout = 5 * time.Second
)

type databaseOpener func(context.Context, orm.Mysql) (*gorm.DB, error)

// Only probe dependencies here. Service construction, migrations and other
// one-time initialization must not be replayed when a dependency is starting.
func connectDependencies(parent context.Context, c config.Config, connect databaseOpener) (*gorm.DB, *redis.Client, error) {
	ctx, cancel := context.WithTimeout(parent, startupBudget)
	defer cancel()

	m := orm.Mysql{Config: c.DatabaseConfig()}
	var db *gorm.DB
	open := func(attempt context.Context) error {
		var err error
		db, err = connect(attempt, m)
		return err
	}
	switch m.Driver() {
	case orm.DriverMySQL:
		if err := waitForDependency(ctx, "MySQL", open); err != nil {
			if db != nil {
				closeDatabase(db)
			}
			return nil, nil, err
		}
	case orm.DriverPostgres:
		// PostgreSQL remains a single attempt.
		if err := open(ctx); err != nil {
			if ctx.Err() != nil {
				return nil, nil, fmt.Errorf("PostgreSQL startup stopped: %w", ctx.Err())
			}
			return nil, nil, errors.New("PostgreSQL startup connection failed")
		}
	default:
		return nil, nil, errors.New("unsupported database driver")
	}

	opts := redis.Options{Addr: c.Redis.Host, Password: c.Redis.Pass, DB: c.Redis.DB}
	err := waitForDependency(ctx, "Redis", func(attempt context.Context) error {
		return pingRedis(attempt, opts)
	})
	if err != nil {
		closeDatabase(db)
		return nil, nil, err
	}
	return db, redis.NewClient(&opts), nil
}

func closeDatabase(db *gorm.DB) {
	if pool, err := db.DB(); err == nil {
		_ = pool.Close()
	}
}

// Use a short-lived client so the probe's deadline and retry settings do
// not change the behavior of Redis commands during normal operation.
func pingRedis(ctx context.Context, opts redis.Options) error {
	if opts.DB < 0 {
		return errors.New("invalid Redis database index")
	}
	opts.MaxRetries = -1
	opts.ContextTimeoutEnabled = true
	client := redis.NewClient(&opts)
	defer client.Close()
	// A shorter deadline bounds I/O, but cancellation must also interrupt a read.
	stop := context.AfterFunc(ctx, func() { _ = client.Close() })
	defer stop()
	return client.Ping(ctx).Err()
}

func waitForDependency(ctx context.Context, name string, probe func(context.Context) error) error {
	start := time.Now()
	delay := 2 * time.Second
	attempts := 0
	for ctx.Err() == nil {
		attempts++
		attempt, cancel := context.WithTimeout(ctx, attemptTimeout)
		err := probe(attempt)
		if err != nil && attempt.Err() != nil {
			err = attempt.Err()
		}
		cancel()
		if ctx.Err() != nil {
			break
		}
		if err == nil {
			if attempts > 1 {
				logger.Infof("[startup] %s ready after %d attempts", name, attempts)
			}
			return nil
		}
		reason, retry := startupFailure(err)
		if !retry {
			return fmt.Errorf("%s startup failed on attempt %d: %s", name, attempts, reason)
		}
		logger.Infof("[startup] %s unavailable on attempt %d (%s), retrying in %s", name, attempts, reason, delay)
		select {
		case <-ctx.Done():
		case <-time.After(delay):
		}
		delay = min(delay*2, 10*time.Second)
	}
	return fmt.Errorf("%s startup stopped after %d attempts in %s: %w", name, attempts, time.Since(start).Round(time.Millisecond), ctx.Err())
}

// Return only safe labels and numeric codes. Driver error strings may include
// credentials, addresses, or the entire DSN. Unknown failures are not retried.
func startupFailure(err error) (reason string, retry bool) {
	var mysqlErr *mysql.MySQLError
	if errors.As(err, &mysqlErr) {
		switch mysqlErr.Number {
		case 1040, 1053, 1158, 1159, 1160, 1161, 1203:
			retry = true // overloaded, shutting down, or interrupted I/O
		case 1044, 1045:
			return "database access denied", false
		case 1049:
			return "unknown database", false
		}
		return fmt.Sprintf("MySQL error %d", mysqlErr.Number), retry
	}
	for _, code := range []string{"LOADING", "TRYAGAIN", "BUSY", "CLUSTERDOWN", "MASTERDOWN", "max number of clients reached"} {
		if redis.HasErrorPrefix(err, code) {
			return code, true
		}
	}
	for _, code := range []string{"NOAUTH", "WRONGPASS", "NOPERM"} {
		if redis.HasErrorPrefix(err, code) {
			return code, false
		}
	}
	var addrErr *net.AddrError
	var invalidAddr net.InvalidAddrError
	var unknownNetwork net.UnknownNetworkError
	var dnsErr *net.DNSError
	var opErr *net.OpError
	switch {
	case errors.As(err, &addrErr), errors.As(err, &invalidAddr), errors.As(err, &unknownNetwork):
		return "invalid network address", false
	case errors.Is(err, context.DeadlineExceeded):
		return "connection timeout", true
	case errors.Is(err, syscall.ECONNREFUSED):
		return "connection refused", true
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF),
		errors.Is(err, driver.ErrBadConn), errors.Is(err, mysql.ErrInvalidConn):
		return "connection interrupted", true
	case errors.As(err, &dnsErr):
		if dnsErr.Err == "unknown port" {
			return "invalid network port", false
		}
		return "name resolution failed", true
	case errors.As(err, &opErr):
		return "network error", true
	default:
		return "check configuration and credentials", false
	}
}
