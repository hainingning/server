package payment

import (
	"testing"

	"github.com/perfect-panel/server/internal/model/entity/payment"
)

func TestPaymentTogglePreservesPendingOrderConfig(t *testing.T) {
	const stored = `{"type": "alipay", "pid": "123"}`
	if !samePaymentConfig(stored, `{"pid":"123","type":"alipay"}`) ||
		samePaymentConfig(stored, `{"pid":"124","type":"alipay"}`) ||
		samePaymentConfig(stored, `{"pid":"123","type":"alipay","channel_id":"2"}`) {
		t.Fatal("only formatting differences may bypass the pending-order check")
	}
	on := false
	method := &payment.Payment{Enable: &on, Platform: "EPayV2", Config: stored}
	if err := validateEnabledMethod(method, "CNY"); err != nil {
		t.Fatal("disabling must not require valid credentials")
	}
	on = true
	if err := validateEnabledMethod(method, "CNY"); err == nil {
		t.Fatal("invalid configuration was enabled")
	}
}
