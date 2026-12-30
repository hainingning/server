package order

import (
	"github.com/perfect-panel/server/internal/logic/notify"
	"github.com/perfect-panel/server/internal/model/entity/order"
	"github.com/perfect-panel/server/pkg/payment/epayv2"
)

func (l *CloseOrderLogic) settleYifut(o *order.Order) (bool, error) {
	if o.PaymentCurrency == "" {
		return false, nil
	}
	p, err := l.svcCtx.Store.Payment().FindOne(l.ctx, o.PaymentId)
	if err != nil || p.Id != o.PaymentId || p.Platform != "EPayV2" || o.PaymentCurrency != "CNY" {
		return false, ErrPaymentChecking
	}
	client, err := epayv2.Open(p.Config)
	if err != nil {
		return false, ErrPaymentChecking
	}
	res, err := client.Query(l.ctx, epayv2.Order{Number: o.OrderNo, Cents: o.PaymentAmount})
	if err != nil {
		return false, ErrPaymentChecking
	}
	if !res.Paid {
		return false, ErrCannotClose
	}
	if err = notify.SettleYifut(l.ctx, l.svcCtx, o, res.TradeNo); err != nil {
		return false, ErrPaymentChecking
	}
	return true, ErrPaymentReceived
}
