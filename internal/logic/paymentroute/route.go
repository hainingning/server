// Package paymentroute checks eligibility for new orders and checkouts.
// Notifications and reconciliation always use the order's original payment.
package paymentroute

import (
	"net/url"
	"strings"

	"github.com/perfect-panel/server/internal/model/entity/payment"
	platform "github.com/perfect-panel/server/pkg/payment"
	"github.com/perfect-panel/server/pkg/payment/epayv2"
	"github.com/perfect-panel/server/pkg/xerr"
)

// Origin uses the administrator's configured domain, never request headers.
func Origin(domain string) (string, error) {
	u, err := url.Parse(domain)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil ||
		strings.ContainsAny(domain, "?#") || (u.Path != "" && u.Path != "/") || u.RawPath != "" {
		return "", epayv2.ErrConfig
	}
	return "https://" + u.Host, nil
}

func Validate(p *payment.Payment, currency string) error {
	if p == nil || p.Enable == nil || !*p.Enable || platform.ParsePlatform(p.Platform) == platform.UNSUPPORTED {
		return xerr.NewErrCode(xerr.PaymentMethodNotFound)
	}
	if p.Platform == platform.EPayV2.String() {
		if _, err := Origin(p.Domain); err != nil || currency != "CNY" {
			return xerr.NewErrCode(xerr.PaymentMethodNotFound)
		}
		if _, err := epayv2.Open(p.Config); err != nil {
			return xerr.NewErrCode(xerr.PaymentMethodNotFound)
		}
	}
	return nil
}

func Filter(list []*payment.Payment, currency string) []*payment.Payment {
	out := make([]*payment.Payment, 0, len(list))
	for _, p := range list {
		if Validate(p, currency) == nil {
			out = append(out, p)
		}
	}
	return out
}
