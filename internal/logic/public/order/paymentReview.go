package order

import (
	"context"
	"errors"
	"time"

	"github.com/perfect-panel/server/internal/model/dto"
	"github.com/perfect-panel/server/internal/repository"
	"github.com/perfect-panel/server/pkg/xerr"
)

var (
	ErrCannotClose     = xerr.NewErrCodeMsg(xerr.PaymentCannotClose, "PAYMENT_CANNOT_CLOSE")
	ErrPaymentChecking = xerr.NewErrCodeMsg(xerr.PaymentChecking, "PAYMENT_CHECKING")
	ErrPaymentReceived = xerr.NewErrCodeMsg(xerr.PaymentReceived, "PAYMENT_RECEIVED")
)

func allowLocalClose(ctx context.Context, tx repository.Store, id int64) error {
	r, err := repository.LockReview(ctx, tx, id)
	if err != nil {
		return err
	}
	if r.State != "" {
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
		var due bool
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
			due = review.ScheduleProbe(time.Now())
			if !due {
				return nil
			}
			return review.Save(l.ctx, tx)
		})
		if err != nil || !due {
			return err
		}
	}
	err = l.CloseOrder(&dto.CloseOrderRequest{OrderNo: no})
	if errors.Is(err, ErrCannotClose) || errors.Is(err, ErrPaymentReceived) {
		return nil
	}
	return err
}
