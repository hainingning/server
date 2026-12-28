package svc

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/go-sql-driver/mysql"
	"github.com/perfect-panel/server/internal/config"
	"github.com/perfect-panel/server/pkg/logger/logtest"
	"github.com/perfect-panel/server/pkg/orm"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestStartupRetrySchedule(t *testing.T) {
	for _, tc := range []struct {
		name string
		want []int
	}{
		{"ready", []int{0}},
		{"boot race", []int{0, 2}},
		{"capped backoff", []int{0, 2, 6, 14, 24, 34}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logs := logtest.NewCollector(t)
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				var times []int
				err := waitForDependency(t.Context(), "MySQL", func(ctx context.Context) error {
					times = append(times, int(time.Since(start)/time.Second))
					if len(times) < len(tc.want) {
						return fmt.Errorf("secret-dsn: %w", &net.OpError{Op: "dial", Err: syscall.ECONNREFUSED})
					}
					return nil
				})
				require.NoError(t, err)
				require.Equal(t, tc.want, times)
			})
			require.NotContains(t, logs.String(), "secret-dsn")
			if len(tc.want) > 1 {
				require.Contains(t, logs.String(), "connection refused")
			}
		})
	}
}

func TestStartupPermanentFailure(t *testing.T) {
	for _, cause := range []error{
		&mysql.MySQLError{Number: 1045, Message: "secret"},
		&mysql.MySQLError{Number: 1049, Message: "secret"},
		&net.OpError{Op: "dial", Err: &net.AddrError{Err: "invalid port", Addr: "secret"}},
		errors.New("bad DSN: secret"),
	} {
		calls := 0
		err := waitForDependency(t.Context(), "MySQL", func(context.Context) error {
			calls++
			return cause
		})
		require.Error(t, err)
		require.Equal(t, 1, calls)
		require.NotContains(t, err.Error(), "secret")
	}
}

func TestStartupTimeoutAndCancellation(t *testing.T) {
	t.Run("attempt times out then recovers", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			start := time.Now()
			calls := 0
			err := waitForDependency(t.Context(), "MySQL", func(ctx context.Context) error {
				calls++
				if calls == 1 {
					<-ctx.Done()
					return ctx.Err()
				}
				return nil
			})
			require.NoError(t, err)
			require.Equal(t, 2, calls)
			require.Equal(t, 7*time.Second, time.Since(start))
		})
	})
	t.Run("shared deadline interrupts backoff", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), startupBudget)
			defer cancel()
			start := time.Now()
			time.Sleep(117 * time.Second) // consumed by MySQL
			calls := 0
			err := waitForDependency(ctx, "Redis", func(context.Context) error {
				calls++
				return syscall.ECONNREFUSED
			})
			require.ErrorIs(t, err, context.DeadlineExceeded)
			require.ErrorContains(t, err, "Redis")
			require.Equal(t, 2, calls)
			require.Equal(t, 120*time.Second, time.Since(start))
		})
	})
	t.Run("cancel during backoff", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			start := time.Now()
			time.AfterFunc(time.Second, cancel)
			err := waitForDependency(ctx, "Redis", func(context.Context) error {
				return syscall.ECONNREFUSED
			})
			require.ErrorIs(t, err, context.Canceled)
			require.Equal(t, time.Second, time.Since(start))
		})
	})
	t.Run("already canceled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		err := waitForDependency(ctx, "MySQL", func(context.Context) error {
			t.Fatal("unexpected attempt")
			return nil
		})
		require.ErrorIs(t, err, context.Canceled)
	})
}

func TestStartupInvalidDSN(t *testing.T) {
	logs := logtest.NewCollector(t)
	c := config.Config{Database: orm.Config{Dbname: "test", Password: "secret", Config: "timeout=secret"}}
	_, _, err := connectDependencies(t.Context(), c, orm.ConnectDatabaseContext)
	require.ErrorContains(t, err, "MySQL")
	require.NotContains(t, err.Error()+logs.String(), "secret")
}

func TestStartupRedisFailureClosesDatabase(t *testing.T) {
	s := miniredis.RunT(t)
	s.RequireAuth("correct")
	c := config.Config{Redis: config.RedisConfig{Host: s.Addr(), Pass: "wrong"}}
	// sql.Open is lazy. No database server is needed to observe a closed pool.
	pool, err := sql.Open("mysql", "test@tcp(127.0.0.1:1)/test")
	require.NoError(t, err)
	defer pool.Close()
	calls := 0
	db, rds, err := connectDependencies(t.Context(), c, func(context.Context, orm.Mysql) (*gorm.DB, error) {
		calls++
		return &gorm.DB{Config: &gorm.Config{ConnPool: pool}}, nil
	})
	require.ErrorContains(t, err, "Redis")
	require.Equal(t, 1, calls)
	require.Nil(t, db)
	require.Nil(t, rds)
	require.ErrorContains(t, pool.Ping(), "database is closed")
}

func TestStartupCancelStalledHandshake(t *testing.T) {
	for _, name := range []string{"MySQL", "Redis"} {
		t.Run(name, func(t *testing.T) {
			listener, err := net.ListenTCP("tcp", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
			require.NoError(t, err)
			defer listener.Close()
			require.NoError(t, listener.SetDeadline(time.Now().Add(3*time.Second)))
			addr := listener.Addr().String()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan error, 1)
			go func() {
				done <- waitForDependency(ctx, name, func(attempt context.Context) error {
					if name == "Redis" {
						return pingRedis(attempt, redis.Options{Addr: addr})
					}
					_, err := orm.ConnectDatabaseContext(attempt, orm.Mysql{Config: orm.Config{Addr: addr, Dbname: "test"}})
					return err
				})
			}()
			conn, err := listener.Accept()
			require.NoError(t, err)
			defer conn.Close()
			if name == "Redis" {
				// Wait until the client is expecting a reply to HELLO.
				require.NoError(t, conn.SetReadDeadline(time.Now().Add(3*time.Second)))
				_, err = conn.Read(make([]byte, 128))
				require.NoError(t, err)
			}
			cancel()
			select {
			case err := <-done:
				require.ErrorIs(t, err, context.Canceled)
			case <-time.After(2 * time.Second):
				t.Fatal("cancellation did not interrupt the handshake")
			}
		})
	}
}

func TestStartupRedisProbe(t *testing.T) {
	s := miniredis.RunT(t)
	opts := redis.Options{Addr: s.Addr(), Password: "secret", DB: 1}
	s.RequireAuth("correct")
	err := waitForDependency(t.Context(), "Redis", func(ctx context.Context) error {
		return pingRedis(ctx, opts)
	})
	require.ErrorContains(t, err, "Redis")
	require.NotContains(t, err.Error(), "secret")
	require.Equal(t, 1, s.TotalConnectionCount())

	opts.Password = "correct"
	s.SetError("LOADING data")
	err = pingRedis(t.Context(), opts)
	reason, retry := startupFailure(err)
	require.True(t, retry)
	require.Equal(t, "LOADING", reason)
	s.SetError("")
	require.NoError(t, pingRedis(t.Context(), opts))
	require.Equal(t, 3, s.TotalConnectionCount())
	require.Eventually(t, func() bool { return s.CurrentConnectionCount() == 0 }, time.Second, time.Millisecond)
}
