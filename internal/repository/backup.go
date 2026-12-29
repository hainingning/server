package repository

import (
	"context"
	"errors"
	"time"

	"github.com/perfect-panel/server/internal/backup"
	"github.com/perfect-panel/server/internal/model/entity/user"
	"github.com/perfect-panel/server/pkg/timeutil"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type resetReceipt struct {
	UserSubscribeID int64  `gorm:"primaryKey;autoIncrement:false"`
	OperationID     string `gorm:"primaryKey"`
}

func (resetReceipt) TableName() string { return "subscription_reset_receipt" }

type ResetReason uint8

const (
	ResetAdmin ResetReason = iota
	ResetPaid
	ResetRenewal
	ResetQuota
)

// A reset is explicit, even when the user has only consumed backup traffic.
// Token changes and ordinary subscription edits never call this method.
func (m *userRepo) ResetTraffic(ctx context.Context, data *user.Subscribe, reason ResetReason, operationID ...string) error {
	err := m.ExecNoCacheCtx(ctx, func(db *gorm.DB) error {
		return db.Transaction(func(tx *gorm.DB) error {
			rows, err := backup.Lock(tx, []int64{data.Id})
			if err != nil {
				return err
			}
			if len(rows) != 1 {
				return gorm.ErrRecordNotFound
			}
			current := rows[0]
			now := timeutil.Now()
			if current.UserId != data.UserId || current.SubscribeId != data.SubscribeId || current.Token != data.Token {
				return errors.New("subscription changed before reset")
			}
			if len(operationID) > 0 && operationID[0] != "" {
				if len(operationID[0]) > 80 {
					return errors.New("invalid reset operation")
				}
				key := resetReceipt{UserSubscribeID: current.Id, OperationID: operationID[0]}
				var count int64
				if err := tx.Model(&resetReceipt{}).Where(&key).Count(&count).Error; err != nil {
					return err
				}
				if count > 0 {
					*data = *current
					return nil
				}
				if err := tx.Create(&key).Error; err != nil {
					return err
				}
			}
			switch reason {
			case ResetPaid:
				if !backup.Eligible(current, now) {
					return errors.New("subscription no longer eligible for paid reset")
				}
			case ResetRenewal, ResetQuota:
				if current.Status == user.SubscribeStatusDeducted || current.Status == user.SubscribeStatusStopped {
					return errors.New("cannot renew or reset inactive subscription")
				}
				current.ExpireTime = data.ExpireTime
				current.Status = data.Status
				current.FinishedAt = data.FinishedAt
			}
			if backup.Eligible(current, now) {
				current.Status = user.SubscribeStatusActive
				current.FinishedAt = nil
			}
			current.Upload, current.Download = 0, 0
			if _, err := advanceCycles(tx, rows, ""); err != nil {
				return err
			}
			columns := []string{"upload", "download", "status", "finished_at"}
			if reason == ResetQuota || reason == ResetRenewal {
				columns = append(columns, "expire_time")
			}
			if err := tx.Select(columns).Updates(current).Error; err != nil {
				return err
			}
			*data = *current
			return nil
		})
	})
	if err == nil {
		_ = m.ClearSubscribeCache(ctx, data)
	}
	return err
}

// All callers hold the parent subscription rows FOR UPDATE. A scheduled retry on
// the same day must not clear usage accrued since the successful first run.
func advanceCycles(tx *gorm.DB, subs []*user.Subscribe, day string) ([]int64, error) {
	if len(subs) == 0 {
		return nil, nil
	}
	var ids, plans []int64
	for _, s := range subs {
		ids = append(ids, s.Id)
		plans = append(plans, s.SubscribeId)
	}
	rules, err := backup.Rules(tx, plans...)
	if err != nil {
		return nil, err
	}
	usages, err := backup.Usages(tx.Clauses(clause.Locking{Strength: "UPDATE"}), ids)
	if err != nil {
		return nil, err
	}
	var reset []int64
	for _, s := range subs {
		u, exists := usages[s.Id]
		if exists || rules[s.SubscribeId].PlanID != 0 {
			if day != "" && u.ResetDay == day {
				continue
			}
			if !exists {
				u = backup.Usage{UserSubscribeID: s.Id, CycleNo: 1}
			}
			u.CycleNo++
			u.Upload, u.Download = 0, 0
			if day != "" {
				u.ResetDay = day
			}
			if err := tx.Save(&u).Error; err != nil {
				return nil, err
			}
		}
		reset = append(reset, s.Id)
	}
	return reset, nil
}

func scheduledReset(tx *gorm.DB, ids []int64, now time.Time) error {
	subs, err := backup.Lock(tx, ids)
	if err != nil {
		return err
	}
	valid := subs[:0]
	for _, s := range subs {
		if backup.Eligible(s, now) {
			valid = append(valid, s)
		}
	}
	reset, err := advanceCycles(tx, valid, now.Format(time.DateOnly))
	if err != nil || len(reset) == 0 {
		return err
	}
	return tx.Model(&user.Subscribe{}).Where("id IN ?", reset).Updates(map[string]any{"upload": 0, "download": 0, "status": user.SubscribeStatusActive, "finished_at": nil}).Error
}

func (m *userRepo) ToggleSubscription(ctx context.Context, sub *user.Subscribe) error {
	err := m.ExecNoCacheCtx(ctx, func(db *gorm.DB) error {
		return db.Transaction(func(tx *gorm.DB) error {
			rows, err := backup.Lock(tx, []int64{sub.Id})
			if err != nil {
				return err
			}
			if len(rows) != 1 {
				return gorm.ErrRecordNotFound
			}
			s := rows[0]
			now := timeutil.Now()
			if s.Status != sub.Status || backup.Expired(s, now) {
				return errors.New("subscription changed or expired")
			}
			switch s.Status {
			case user.SubscribeStatusFinished:
				rules, err := backup.Rules(tx, s.SubscribeId)
				if err != nil {
					return err
				}
				states, err := backup.States(tx, rows, rules, now)
				if err != nil {
					return err
				}
				if !states[s.Id].BackupOK {
					return errors.New("subscription exhausted")
				}
				fallthrough
			case user.SubscribeStatusActive:
				s.Status = user.SubscribeStatusStopped
			case user.SubscribeStatusStopped:
				s.Status = user.SubscribeStatusActive
				s.FinishedAt = nil
				if backup.Exhausted(s) {
					s.Status = user.SubscribeStatusFinished
					s.FinishedAt = &now
				}
			default:
				return errors.New("invalid subscription status")
			}
			if err := tx.Select("status", "finished_at").Updates(s).Error; err != nil {
				return err
			}
			*sub = *s
			return nil
		})
	})
	if err == nil {
		_ = m.ClearSubscribeCache(ctx, sub)
	}
	return err
}
