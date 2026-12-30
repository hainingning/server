package middleware

import (
	"errors"
	"strings"
	"testing"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/perfect-panel/server/pkg/result"
)

func TestPaymentTraceOmitsCredentials(t *testing.T) {
	for _, route := range []string{"/v1/notify/EPayV2/private-value?sign=private-value", "/v1/public/portal/order/yifut?ticket=private-value", "/v1/public/portal/order/status?checkout_token=private-value"} {
		ctx := app.NewContext(0)
		ctx.Request.SetRequestURI(route)
		if !sensitivePaymentRoute(string(ctx.Path())) {
			t.Fatal("not classified")
		}
		for _, a := range requestAttributes(ctx) {
			if strings.Contains(a.Value.Emit(), "private-value") {
				t.Fatal("payment trace not redacted")
			}
		}
	}
}

func TestRequestError_returnsParameterError_whenNativeContextHasRecordedParameterError(t *testing.T) {
	// Given
	ctx := app.NewContext(0)
	result.ParamErrorResult(ctx, errors.New("missing token"))

	// When
	got := requestError(ctx)

	// Then
	if got == nil || got.Error() != "missing token" {
		t.Fatalf("expected parameter error %q, got %v", "missing token", got)
	}
}
