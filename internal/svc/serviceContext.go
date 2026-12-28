package svc

import (
	"context"

	"github.com/perfect-panel/server/pkg/device"
	"github.com/perfect-panel/server/pkg/exchangeRate"

	"github.com/perfect-panel/server/internal/config"
	"github.com/perfect-panel/server/internal/repository"
	"github.com/perfect-panel/server/pkg/limit"
	"github.com/perfect-panel/server/pkg/nodeMultiplier"
	"github.com/perfect-panel/server/pkg/orm"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
	"github.com/hibiken/asynq"
	"github.com/redis/go-redis/v9"
)

type ServiceContext struct {
	Redis        *redis.Client
	Config       config.Config
	Queue        *asynq.Client
	Inspector    *asynq.Inspector
	ExchangeRate *exchangeRate.Cache
	GeoIP        *IPLocation
	Store        repository.Store

	//NodeCache   *cache.NodeCacheClient
	Restart               func() error
	TelegramBot           *tgbotapi.BotAPI
	NodeMultiplierManager *nodeMultiplier.Manager
	AuthLimiter           *limit.PeriodLimit
	DeviceManager         *device.DeviceManager
}

func NewServiceContext(ctx context.Context, c config.Config) (*ServiceContext, error) {
	db, rds, err := connectDependencies(ctx, c, orm.ConnectDatabaseContext)
	if err != nil {
		return nil, err
	}

	// IP location initialize
	geoIP, err := NewIPLocation("./cache/GeoLite2-City.mmdb")
	if err != nil {
		closeDatabase(db)
		_ = rds.Close()
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		_ = geoIP.Close()
		closeDatabase(db)
		_ = rds.Close()
		return nil, err
	}

	authLimiter := limit.NewPeriodLimit(86400, 15, rds, config.SendCountLimitKeyPrefix, limit.Align())
	store := repository.NewGormStore(db, rds)
	srv := &ServiceContext{
		Redis:        rds,
		Config:       c,
		Queue:        NewAsynqClient(c),
		Inspector:    NewAsynqInspector(c),
		ExchangeRate: exchangeRate.NewCache(0),
		GeoIP:        geoIP,
		Store:        store,
		//NodeCache:   cache.NewNodeCacheClient(rds),
		AuthLimiter: authLimiter,
	}
	srv.DeviceManager = NewDeviceManager(srv)
	return srv, nil
}
