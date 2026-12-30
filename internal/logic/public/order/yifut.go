package order

import (
	"context"
	"crypto/sha256"
	"fmt"
	"strings"

	"github.com/perfect-panel/server/internal/logic/notify"
	"github.com/perfect-panel/server/internal/model/entity/order"
	"github.com/perfect-panel/server/internal/repository"
	"github.com/perfect-panel/server/pkg/logger"
	"github.com/perfect-panel/server/pkg/payment/epayv2"
)

func (l *CloseOrderLogic) settleYifut(o *order.Order, automatic bool) (bool, error) {
	if o.PaymentCurrency == "" {
		return false, nil
	}
	p, err := l.svcCtx.Store.Payment().FindOne(l.ctx, o.PaymentId)
	if err != nil || p.Id != o.PaymentId || p.Platform != "EPayV2" || o.PaymentCurrency != "CNY" || o.PaymentAmount <= 0 || o.PaymentAmount != o.Amount {
		return false, ErrPaymentChecking
	}
	client, err := epayv2.Open(p.Config)
	if err != nil {
		return false, ErrPaymentChecking
	}
	expected := epayv2.Order{Number: o.OrderNo, Cents: o.PaymentAmount}
	paid, err := probeYifut(l.ctx, client, expected, client.CanClose(automatic), func(trade, stage, receipt string) (bool, error) {
		return l.closeStep(o, client.Binding(), trade, stage, receipt)
	})
	if err != nil || paid == "" {
		return false, err
	}
	if err = notify.SettleYifut(l.ctx, l.svcCtx, o, paid); err != nil {
		return false, ErrPaymentChecking
	}
	return true, ErrPaymentReceived
}

type yifutCloser interface {
	Query(context.Context, epayv2.Order) (epayv2.Result, error)
	Close(context.Context, epayv2.Order, string) (string, error)
}

// Empty trade and nil error is the ONLY decision allowing a local cancellation.
// Do not hold a database transaction during either gateway request.
func probeYifut(ctx context.Context, c yifutCloser, expected epayv2.Order, enabled bool, step func(trade, stage, receipt string) (bool, error)) (string, error) {
	first, err := c.Query(ctx, expected)
	if err != nil || first.TradeNo == "" {
		return "", ErrPaymentChecking
	}
	if first.Paid {
		return first.TradeNo, nil
	}
	if !enabled {
		// A previous manual close may have succeeded but lost its final query.
		// A read-only retry can verify that receipt without sending another close.
		confirmed, err := step(first.TradeNo, "verify", "")
		if err != nil || confirmed {
			return "", err
		}
		return "", ErrCannotClose
	}
	confirmed, err := step(first.TradeNo, "closing", "")
	if err != nil || confirmed {
		return "", err
	}

	receipt, closeErr := c.Close(ctx, expected, first.TradeNo)
	stage := "confirmed"
	if closeErr != nil || receipt == "" {
		stage = "unknown"
	}
	confirmed, err = step(first.TradeNo, stage, receipt)
	// A timeout can hide a concurrent payment. Always re-query, never resend.
	last, queryErr := c.Query(ctx, expected)
	if queryErr == nil && last.Paid && last.TradeNo != "" {
		return last.TradeNo, nil
	}
	if err != nil {
		return "", err
	}
	if !confirmed || queryErr != nil || last.TradeNo != first.TradeNo {
		return "", ErrPaymentChecking
	}
	return "", nil
}

func (l *CloseOrderLogic) closeStep(o *order.Order, binding, trade, stage, receipt string) (bool, error) {
	var confirmed bool
	err := l.svcCtx.Store.InTx(l.ctx, func(tx repository.Store) error {
		current, err := tx.Order().FindOneByOrderNoForUpdate(l.ctx, o.OrderNo)
		if err != nil {
			return ErrPaymentChecking
		}
		if err = checkPending(current, o); err != nil {
			return err
		}
		r, err := repository.LockReview(l.ctx, tx, o.Id)
		if err != nil {
			return ErrPaymentChecking
		}
		if err = advanceClose(r, binding, trade, stage, receipt); err != nil {
			return err
		}
		confirmed = r.State == "confirmed"
		if stage == "verify" {
			return nil
		}
		if err = r.Save(l.ctx, tx); err != nil {
			return ErrPaymentChecking
		}
		return nil
	})
	if stage == "unknown" || (stage == "confirmed" && err == ErrPaymentChecking) {
		l.Errorw("Yifut closure needs reconciliation", logger.Field("orderId", o.Id))
	}
	return confirmed, err
}

// Serialize on the order row. Only the issued -> closing transition permits
// sending a request. A worker crash in "closing" requires manual review.
func advanceClose(r *repository.PaymentReview, binding, trade, stage, receipt string) error {
	ref := fmt.Sprintf("%x", sha256.Sum256([]byte(binding+":"+trade)))
	switch stage {
	case "verify":
		if r.State == "confirmed" && !strings.HasPrefix(r.Evidence, ref+":") {
			return ErrPaymentChecking
		}
		return nil
	case "closing":
		if r.State == "confirmed" && strings.HasPrefix(r.Evidence, ref+":") {
			return nil
		}
		if r.State != "issued" || r.Evidence != binding {
			return ErrPaymentChecking
		}
		r.Evidence = ref
	case "confirmed", "unknown":
		if r.State != "closing" || r.Evidence != ref {
			return ErrPaymentChecking
		}
		if stage == "confirmed" {
			if receipt == "" {
				return ErrPaymentChecking
			}
			r.Evidence = ref + ":" + receipt
		}
	default:
		return ErrPaymentChecking
	}
	r.State = stage
	return nil
}
