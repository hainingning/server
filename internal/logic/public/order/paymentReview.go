package order

import (
	"context"
	"errors"
	"time"

	"github.com/perfect-panel/server/internal/model/dto"
	"github.com/perfect-panel/server/internal/model/entity/order"
	"github.com/perfect-panel/server/internal/repository"
	"github.com/perfect-panel/server/pkg/logger"
	"github.com/perfect-panel/server/pkg/xerr"
)

var (
	ErrCannotClose     = xerr.NewErrCodeMsg(xerr.PaymentCannotClose, "PAYMENT_CANNOT_CLOSE")
	ErrPaymentChecking = xerr.NewErrCodeMsg(xerr.PaymentChecking, "PAYMENT_CHECKING")
	ErrPaymentReceived = xerr.NewErrCodeMsg(xerr.PaymentReceived, "PAYMENT_RECEIVED")
)

func checkPending(current, expected *order.Order) error {
	if current.Status == 2 || current.Status == 5 {
		return ErrPaymentReceived
	}
	if current.Status != 1 || current.Id != expected.Id || current.Method != expected.Method || current.PaymentId != expected.PaymentId ||
		current.PaymentCurrency != expected.PaymentCurrency || current.PaymentAmount != expected.PaymentAmount || current.Amount != expected.Amount || current.TradeNo != "" {
		return ErrPaymentChecking
	}
	return nil
}

func allowLocalClose(ctx context.Context, tx repository.Store, current *order.Order) error {
	r, err := repository.LockReview(ctx, tx, current.Id)
	if err != nil {
		return err
	}
	if current.Method == "EPayV2" && current.PaymentCurrency == "CNY" && r.State == "confirmed" && r.Evidence != "" {
		return nil
	}
	if r.State != "" || current.PaymentCurrency != "" {
		return ErrPaymentChecking
	}
	return nil
}

// ReconcileExpired is shared by the delayed job and the periodic fallback.
// Claim the next probe before doing network I/O. A failed worker cannot lose the order.
func (l *CloseOrderLogic) ReconcileExpired(no string) error {
	o, err := l.svcCtx.Store.Order().FindOneByOrderNo(l.ctx, no)
	if err != nil {
		return err
	}
	if o.Status != 1 {
		return nil
	}
	if o.Method == "EPay" || o.Method == "EPayV2" {
		var due, manual bool
		err = l.svcCtx.Store.InTx(l.ctx, func(tx repository.Store) error {
			current, e := tx.Order().FindOneByOrderNoForUpdate(l.ctx, no)
			if e != nil || current.Status != 1 {
				return e
			}
			review, e := repository.LockReview(l.ctx, tx, current.Id)
			if e != nil {
				return e
			}
			if review.State == "legacy" && current.PaymentCurrency == "" {
				return nil
			}
			now := time.Now()
			if review.NeedsManualReview(now) {
				manual = true
				review.RetryAt = -1
				return review.Save(l.ctx, tx)
			}
			due = review.ScheduleProbe(now)
			if !due {
				return nil
			}
			return review.Save(l.ctx, tx)
		})
		if err == nil && manual {
			l.Errorw("Pending payment requires manual reconciliation", logger.Field("orderId", o.Id))
		}
		if err != nil || !due {
			return err
		}
	}
	err = l.close(&dto.CloseOrderRequest{OrderNo: no}, false, true)
	if errors.Is(err, ErrCannotClose) || errors.Is(err, ErrPaymentReceived) {
		return nil
	}
	return err
}
