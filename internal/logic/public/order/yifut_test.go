package order

import (
	"context"
	"testing"

	"github.com/perfect-panel/server/internal/model/entity/order"
	"github.com/perfect-panel/server/internal/repository"
	"github.com/perfect-panel/server/pkg/payment/epayv2"
)

type simulatedClose struct {
	responses []epayv2.Result
	fail      bool
	calls     int
}

func (g *simulatedClose) Query(context.Context, epayv2.Order) (epayv2.Result, error) {
	if len(g.responses) == 0 {
		return epayv2.Result{}, epayv2.ErrUnknown
	}
	res := g.responses[0]
	g.responses = g.responses[1:]
	return res, nil
}
func (g *simulatedClose) Close(context.Context, epayv2.Order, string) (string, error) {
	g.calls++
	if g.fail {
		return "", epayv2.ErrUnknown
	}
	return "receipt", nil
}
func TestYifutCloseDecisions(t *testing.T) {
	unpaid := epayv2.Result{TradeNo: "gateway-id"}
	paid := epayv2.Result{Paid: true, TradeNo: "gateway-id"}
	for _, tc := range []struct {
		name           string
		results        []epayv2.Result
		disabled, fail bool
		wantTrade      string
		wantError      error
		wantCalls      int
		state          string
	}{
		{"paid first", []epayv2.Result{paid}, false, false, paid.TradeNo, nil, 0, "issued"},
		{"query failed", nil, false, false, "", ErrPaymentChecking, 0, "issued"},
		{"no capability", []epayv2.Result{unpaid}, true, false, "", ErrCannotClose, 0, "issued"},
		{"confirmed", []epayv2.Result{unpaid, unpaid}, false, false, "", nil, 1, "confirmed"},
		{"payment won", []epayv2.Result{unpaid, paid}, false, false, paid.TradeNo, nil, 1, "confirmed"},
		{"timeout then paid", []epayv2.Result{unpaid, paid}, false, true, paid.TradeNo, nil, 1, "unknown"},
		{"timeout", []epayv2.Result{unpaid, unpaid}, false, true, "", ErrPaymentChecking, 1, "unknown"},
		{"no final query", []epayv2.Result{unpaid}, false, false, "", ErrPaymentChecking, 1, "confirmed"},
		{"different trade", []epayv2.Result{unpaid, {TradeNo: "changed"}}, false, false, "", ErrPaymentChecking, 1, "confirmed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := &simulatedClose{responses: tc.results, fail: tc.fail}
			r := &repository.PaymentReview{State: "issued", Evidence: "binding"}
			step := func(trade, state, receipt string) (bool, error) {
				e := advanceClose(r, "binding", trade, state, receipt)
				return r.State == "confirmed", e
			}
			got, err := probeYifut(context.Background(), g, epayv2.Order{Number: "local", Cents: 100}, !tc.disabled, step)
			if got != tc.wantTrade || err != tc.wantError || g.calls != tc.wantCalls || r.State != tc.state {
				t.Fatalf("got %q err=%v calls=%d state=%s", got, err, g.calls, r.State)
			}
			if g.calls == 1 {
				g.responses = []epayv2.Result{unpaid}
				_, retry := probeYifut(context.Background(), g, epayv2.Order{Number: "local", Cents: 100}, true, step)
				if g.calls != 1 || (tc.fail && retry != ErrPaymentChecking) {
					t.Fatal("ambiguous close retried or cleared")
				}
			}
		})
	}
}
func TestYifutReadOnlyRecheckAfterConfirmedClose(t *testing.T) {
	r := &repository.PaymentReview{State: "issued", Evidence: "binding"}
	step := func(trade, stage, receipt string) (bool, error) {
		err := advanceClose(r, "binding", trade, stage, receipt)
		return r.State == "confirmed", err
	}
	g := &simulatedClose{responses: []epayv2.Result{{TradeNo: "trade"}}}
	o := epayv2.Order{Number: "order", Cents: 100}
	if _, err := probeYifut(context.Background(), g, o, true, step); err != ErrPaymentChecking || r.State != "confirmed" {
		t.Fatal("must not finalize until the post-close query succeeds")
	}
	g.responses = []epayv2.Result{{TradeNo: "other"}, {TradeNo: "trade"}}
	if _, err := probeYifut(context.Background(), g, o, false, step); err != ErrPaymentChecking {
		t.Fatal("accepted evidence for a different transaction")
	}
	if paid, err := probeYifut(context.Background(), g, o, false, step); err != nil || paid != "" || g.calls != 1 {
		t.Fatal("did not reuse confirmed close exactly once", paid, err, g.calls)
	}
}

func TestYifutCloseRechecksPendingAndIssuance(t *testing.T) {
	o := order.Order{Id: 11, Method: "EPayV2", Status: 1, PaymentId: 7}
	current := o
	current.PaymentCurrency = "CNY"
	if checkPending(&current, &o) != ErrPaymentChecking {
		t.Fatal("missed concurrent checkout")
	}
	current.Status = 2
	if checkPending(&current, &o) != ErrPaymentReceived {
		t.Fatal("missed concurrent payment")
	}
	r := &repository.PaymentReview{State: "issued", Evidence: "a"}
	if advanceClose(r, "different", "x", "closing", "") == nil {
		t.Fatal("changed channel")
	}
	if advanceClose(r, "a", "x", "closing", "") != nil || advanceClose(r, "a", "x", "closing", "") == nil {
		t.Fatal("simultaneous claims")
	}
	if advanceClose(r, "a", "x", "confirmed", "proof") != nil || advanceClose(r, "a", "changed", "closing", "") == nil {
		t.Fatal("wrong gateway trade")
	}
}
