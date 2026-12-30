package notify

import (
	"context"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/hibiken/asynq"
	"github.com/perfect-panel/server/internal/model/entity/order"
	"github.com/perfect-panel/server/internal/model/entity/payment"
	"github.com/perfect-panel/server/internal/svc"
	"github.com/perfect-panel/server/pkg/payment/epayv2"
)

type fakeYifut struct {
	result  epayv2.Result
	invalid bool
}

func (f *fakeYifut) VerifyNotice(_ map[string]string, o epayv2.Order) error {
	if f.invalid || o.Cents != 5000 || o.Number != "order-1" {
		return epayv2.ErrInvalid
	}
	return nil
}
func (f *fakeYifut) Query(context.Context, epayv2.Order) (epayv2.Result, error) { return f.result, nil }

func TestYifutCallbackRequiresBothProofsAndOneActivation(t *testing.T) {
	ctx := context.Background()
	queue := asynq.NewClient(asynq.RedisClientOpt{Addr: miniredis.RunT(t).Addr()})
	defer queue.Close()
	o := &order.Order{Id: 1, OrderNo: "order-1", Method: "EPayV2", PaymentId: 10, Amount: 5000, PaymentAmount: 5000, PaymentCurrency: "CNY", Status: 1}
	p := &payment.Payment{Id: 10, Platform: "EPayV2"}
	r := &callbackOrderRepo{order: o}
	s := &svc.ServiceContext{Store: callbackStore{orders: r}, Queue: queue}
	f := &fakeYifut{result: epayv2.Result{Paid: true, TradeNo: "trade-1"}}
	accept := func() error { return acceptYifut(ctx, s, f, p, o, map[string]string{"trade_no": "trade-1"}) }
	reject := func() {
		t.Helper()
		if accept() == nil || r.markCount != 0 {
			t.Fatal("unverified order was accepted")
		}
	}
	o.Method = "EPay"
	reject()
	o.Method = "EPayV2"
	p.Id++
	reject()
	p.Id--
	o.Amount++
	reject()
	o.Amount--
	f.invalid = true
	reject()
	f.invalid = false
	f.result.Paid = false
	reject()
	f.result.Paid = true
	f.result.TradeNo = "another"
	reject()
	f.result.TradeNo = "trade-1"
	for _, status := range []uint8{1, 2, 5} {
		o.Status = status
		if err := accept(); err != nil || r.markCount != 1 {
			t.Fatalf("status %d: %v; marked %d times", status, err, r.markCount)
		}
	}
}
