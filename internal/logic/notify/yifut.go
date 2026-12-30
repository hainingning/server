package notify

import (
	"context"
	"crypto/sha256"
	"fmt"

	"github.com/perfect-panel/server/internal/model/entity/order"
	"github.com/perfect-panel/server/internal/model/entity/payment"
	"github.com/perfect-panel/server/internal/repository"
	"github.com/perfect-panel/server/internal/svc"
	"github.com/perfect-panel/server/pkg/constant"
	"github.com/perfect-panel/server/pkg/logger"
	"github.com/perfect-panel/server/pkg/payment/epayv2"
)

type yifutGateway interface {
	VerifyNotice(map[string]string, epayv2.Order) error
	Query(context.Context, epayv2.Order) (epayv2.Result, error)
}

func YifutNotify(ctx context.Context, s *svc.ServiceContext, fields map[string]string) error {
	p, ok := ctx.Value(constant.CtxKeyPayment).(*payment.Payment)
	if !ok || p == nil || p.Platform != "EPayV2" || fields["out_trade_no"] == "" || len(fields["out_trade_no"]) > 255 {
		return epayv2.ErrInvalid
	}
	c, err := epayv2.Open(p.Config)
	if err != nil {
		return err
	}
	o, err := s.Store.Order().FindOneByOrderNo(ctx, fields["out_trade_no"])
	if err != nil {
		return err
	}
	return acceptYifut(ctx, s, c, p, o, fields)
}

func acceptYifut(ctx context.Context, s *svc.ServiceContext, c yifutGateway, p *payment.Payment, o *order.Order, m map[string]string) error {
	expected := epayv2.Order{Number: o.OrderNo, Cents: o.PaymentAmount}
	trade := m["trade_no"]
	if o.Method != "EPayV2" || validateOrderPayment(o, p) != nil || o.PaymentCurrency != "CNY" || o.PaymentAmount <= 0 || o.PaymentAmount != o.Amount || validateTradeNo(trade) != nil || c.VerifyNotice(m, expected) != nil {
		return epayv2.ErrInvalid
	}
	if o.Status == orderStatusFinished && trade == o.TradeNo {
		return nil
	}
	result, err := c.Query(ctx, expected)
	if err != nil || !result.Paid || result.TradeNo != trade {
		return epayv2.ErrUnknown
	}
	return SettleYifut(ctx, s, o, trade)
}

// A confirmed payment after closure must never silently reopen a released reservation.
func SettleYifut(ctx context.Context, s *svc.ServiceContext, o *order.Order, trade string) error {
	if o.Method != "EPayV2" || validateTradeNo(trade) != nil || (o.Status == orderStatusFinished && o.TradeNo == "") {
		return epayv2.ErrInvalid
	}
	err := SettleVerifiedPayment(ctx, s, o, trade)
	if err == nil {
		return nil
	}
	reviewErr := s.Store.InTx(ctx, func(tx repository.Store) error {
		latest, e := tx.Order().FindOneByOrderNoForUpdate(ctx, o.OrderNo)
		if e != nil {
			return e
		}
		if latest.Status != 3 && latest.Status != 4 && (latest.TradeNo == "" || latest.TradeNo == trade) {
			return nil
		}
		r, e := repository.LockReview(ctx, tx, o.Id)
		if e != nil {
			return e
		}
		if r.State != "conflict" {
			r.State = "conflict"
			r.Evidence = fmt.Sprintf("%x", sha256.Sum256([]byte(trade)))
			if e = r.Save(ctx, tx); e != nil {
				return e
			}
			logger.WithContext(ctx).Errorw("Yifut payment requires manual reconciliation", logger.Field("orderId", o.Id))
		}
		return nil
	})
	if reviewErr != nil {
		return reviewErr
	}
	return err
}
