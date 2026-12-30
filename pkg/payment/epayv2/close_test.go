package epayv2

import (
	"context"
	"testing"
)

func TestYifutCloseGateAndReceipt(t *testing.T) {
	c, gw := clients(t)
	t.Setenv("PPANEL_YIFUT_CLOSE_TYPE", "alipay")
	t.Setenv("PPANEL_YIFUT_CLOSE_ENABLED", "")
	t.Setenv("PPANEL_YIFUT_CLOSE_CHANNEL_ID", "7")
	t.Setenv("PPANEL_YIFUT_AUTO_CLOSE", "")
	if c.CanClose(false) {
		t.Fatal("must be opt-in")
	}
	t.Setenv("PPANEL_YIFUT_CLOSE_ENABLED", "true")
	if !c.CanClose(false) || c.CanClose(true) {
		t.Fatal("wrong capabilities")
	}
	t.Setenv("PPANEL_YIFUT_AUTO_CLOSE", "true")
	if !c.CanClose(true) {
		t.Fatal("expected expiry enabled")
	}
	t.Setenv("PPANEL_YIFUT_CLOSE_TYPE", "other")
	if c.CanClose(false) {
		t.Fatal("unverified payment type")
	}
	t.Setenv("PPANEL_YIFUT_CLOSE_TYPE", "alipay")
	t.Setenv("PPANEL_YIFUT_CLOSE_CHANNEL_ID", "8")
	if c.CanClose(false) {
		t.Fatal("different sub-channel")
	}
	for _, tc := range []struct {
		code, trade string
		ok          bool
	}{{"0", "", true}, {"1", "", false}, {"0", "wrong", false}} {
		mockAPI(t, c, gw, func(path string) map[string]string {
			if path != "/api/pay/close" {
				t.Fatal(path)
			}
			return map[string]string{"code": tc.code, "trade_no": tc.trade}
		})
		receipt, e := c.Close(context.Background(), Order{Number: "local", Cents: 5000}, "remote")
		if (e == nil) != tc.ok || (receipt != "") != tc.ok {
			t.Fatal("invalid close result")
		}
	}
}
