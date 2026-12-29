package subscribe

import (
	"context"

	"github.com/perfect-panel/server/internal/backup"
	"github.com/perfect-panel/server/internal/model/dto"
	"github.com/perfect-panel/server/internal/model/entity/user"
	"github.com/perfect-panel/server/internal/repository"
	"github.com/perfect-panel/server/internal/svc"
	"github.com/perfect-panel/server/pkg/logger"
	"github.com/perfect-panel/server/pkg/timeutil"
	"github.com/perfect-panel/server/pkg/xerr"
	"github.com/pkg/errors"
)

type DeleteSubscribeLogic struct {
	logger.Logger
	ctx    context.Context
	svcCtx *svc.ServiceContext
}

// Delete subscribe
func NewDeleteSubscribeLogic(ctx context.Context, svcCtx *svc.ServiceContext) *DeleteSubscribeLogic {
	return &DeleteSubscribeLogic{
		Logger: logger.WithContext(ctx),
		ctx:    ctx,
		svcCtx: svcCtx,
	}
}

func (l *DeleteSubscribeLogic) DeleteSubscribe(req *dto.DeleteSubscribeRequest) error {
	// Check if the subscribe exists
	phase := "check"
	err := l.svcCtx.Store.InTx(l.ctx, func(store repository.Store) error {
		total, err := store.UserSubscription().CountUserSubscribesBySubscribeIdAndStatus(l.ctx, req.Id, 1)
		if err != nil {
			return err
		}
		if total != 0 {
			return errorIsExistActiveUser
		}
		if err := checkBackupInUse(store, req.Id); err != nil {
			return err
		}
		phase = "delete"
		return store.Subscribe().Delete(l.ctx, req.Id)
	})
	if err != nil {
		if errors.Is(err, errorIsExistActiveUser) {
			return errors.Wrapf(xerr.NewErrCode(xerr.SubscribeIsUsedError), "subscribe is used")
		}
		if phase == "delete" {
			l.Logger.Error("[DeleteSubscribeLogic] delete subscribe failed: ", logger.Field("error", err.Error()))
			return errors.Wrapf(xerr.NewErrCode(xerr.DatabaseDeletedError), "delete subscribe failed: %v", err.Error())
		}
		l.Logger.Error("[DeleteSubscribeLogic] check subscribe failed: ", logger.Field("error", err.Error()))
		return errors.Wrapf(xerr.NewErrCode(xerr.DatabaseQueryError), "check subscribe failed: %v", err.Error())
	}
	return nil
}

func checkBackupInUse(store repository.Store, id int64) error {
	db := store.DB()
	rules, err := backup.Rules(db, id)
	if err != nil || !rules[id].Enabled {
		return err
	}
	var subs []*user.Subscribe
	if err := db.Where("subscribe_id = ? AND status = ?", id, user.SubscribeStatusFinished).Find(&subs).Error; err != nil {
		return err
	}
	states, err := backup.States(db, subs, rules, timeutil.Now())
	if err != nil {
		return err
	}
	for _, s := range states {
		if s.BackupOK {
			return errorIsExistActiveUser
		}
	}
	return nil
}
