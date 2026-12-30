package payment

import (
	"encoding/json"
	"reflect"

	"github.com/perfect-panel/server/internal/logic/paymentroute"
	"github.com/perfect-panel/server/internal/model/entity/payment"
	"github.com/perfect-panel/server/pkg/xerr"
	"github.com/pkg/errors"
)

// Changing the order of JSON keys or formatting is not a credential change.
// Keep the original bytes on a toggle if the normalized values are identical.
func samePaymentConfig(a, b string) bool {
	if a == b {
		return true
	}
	var left, right map[string]json.RawMessage
	return json.Unmarshal([]byte(a), &left) == nil && json.Unmarshal([]byte(b), &right) == nil && reflect.DeepEqual(left, right)
}

func validateEnabledMethod(method *payment.Payment, currency string) error {
	if method.Enable != nil && *method.Enable && paymentroute.Validate(method, currency) != nil {
		return xerr.NewErrCodeMsg(400, "INVALID_PAYMENT_CONFIG")
	}
	return nil
}

func validatePaymentFee(mode uint, percent, amount int64) error {
	if mode > 3 || percent < 0 || percent > 100 || amount < 0 {
		return errors.Wrapf(xerr.NewErrCodeMsg(400, "INVALID_PAYMENT_FEE"), "invalid payment fee configuration")
	}
	return nil
}
