package orderLogic

import (
	"context"
	"testing"
	"time"

	"github.com/perfect-panel/server/internal/model/entity/order"
	"github.com/perfect-panel/server/internal/model/entity/subscribe"
	"github.com/perfect-panel/server/internal/model/entity/user"
	"github.com/perfect-panel/server/internal/repository"
	"gorm.io/gorm"
)

type renewalResetStore struct {
	repository.Store
	subscriptions *renewalResetRepo
}

func (s renewalResetStore) UserSubscription() repository.UserSubscriptionRepo { return s.subscriptions }

type renewalResetRepo struct {
	repository.UserSubscriptionRepo
	resets, updates int
}

func (r *renewalResetRepo) ResetTraffic(_ context.Context, _ *user.Subscribe, reason repository.ResetReason, _ ...string) error {
	if reason == repository.ResetRenewal {
		r.resets++
	}
	return nil
}
func (r *renewalResetRepo) UpdateSubscribe(_ context.Context, _ *user.Subscribe, _ ...*gorm.DB) error {
	r.updates++
	return nil
}
func TestRenewalFollowsActualTrafficReset(t *testing.T) {
	now := time.Date(2026, 1, 15, 12, 0, 0, 0, time.UTC)
	yesterday := now.AddDate(0, 0, -1)
	for _, tc := range []struct {
		name            string
		reset, finished bool
		expiry          time.Time
		wantResets      int
	}{
		{"no reset", false, false, now.AddDate(0, 1, 3), 0},
		{"only backup was used", true, false, now.AddDate(0, 1, 3), 1},
		{"same day number", false, false, now.AddDate(0, 1, 0), 1},
		{"finished before reset day", false, true, now.AddDate(0, 1, -1), 1},
		{"expired renewal", false, true, yesterday, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := &renewalResetRepo{}
			s := &user.Subscribe{Id: 5, Status: 1, ExpireTime: tc.expiry}
			if tc.finished {
				s.FinishedAt = &yesterday
				s.Status = 2
			}
			err := applyRenewal(context.Background(), renewalResetStore{subscriptions: repo}, s, &subscribe.Subscribe{UnitTime: "Month", RenewalReset: &tc.reset}, &order.Order{Quantity: 1}, now)
			if err != nil || repo.resets != tc.wantResets || repo.updates+repo.resets != 1 || s.FinishedAt != nil || !s.ExpireTime.After(now) {
				t.Fatal(err, repo, s)
			}
		})
	}
}
