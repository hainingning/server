// Package paymentroute selects a channel for NEW orders only. Never apply it
// to checkout, callback or reconciliation of an already bound order.
package paymentroute

import (
	"context"
	"net/url"
	"os"
	"strconv"
	"strings"

	"github.com/perfect-panel/server/internal/model/entity/payment"
	"github.com/perfect-panel/server/internal/model/entity/user"
	"github.com/perfect-panel/server/pkg/constant"
	platform "github.com/perfect-panel/server/pkg/payment"
	"github.com/perfect-panel/server/pkg/payment/epayv2"
	"github.com/perfect-panel/server/pkg/xerr"
)

func Base() (string, error) {
	u, e := url.Parse(os.Getenv("PPANEL_YIFUT_SITE"))
	if e != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || strings.Trim(u.Path, "/") != "" || u.ForceQuery {
		return "", epayv2.ErrConfig
	}
	return "https://" + u.Host, nil
}

func selected(id int64) bool {
	if id <= 0 {
		return false
	}
	v1, e1 := strconv.ParseInt(os.Getenv("PPANEL_YIFUT_V1_ID"), 10, 64)
	v2, e2 := strconv.ParseInt(os.Getenv("PPANEL_YIFUT_V2_ID"), 10, 64)
	if e1 != nil || e2 != nil || v1 <= 0 || v2 <= 0 || v1 == v2 ||
		strconv.FormatInt(v1, 10) != os.Getenv("PPANEL_YIFUT_V1_ID") || strconv.FormatInt(v2, 10) != os.Getenv("PPANEL_YIFUT_V2_ID") {
		return false
	}
	for _, value := range strings.Split(os.Getenv("PPANEL_YIFUT_NEW_USERS"), ",") {
		v := strings.TrimSpace(value)
		if v == "*" || v == strconv.FormatInt(id, 10) {
			return true
		}
	}
	return false
}

func Validate(ctx context.Context, p *payment.Payment) error {
	u, _ := ctx.Value(constant.CtxKeyUser).(*user.User)
	var id int64
	if u != nil {
		id = u.Id
	}
	return ForUser(id, p)
}

func ForUser(id int64, p *payment.Payment) error {
	if p == nil || p.Enable == nil || !*p.Enable || platform.ParsePlatform(p.Platform) == platform.UNSUPPORTED {
		return xerr.NewErrCode(xerr.PaymentMethodNotFound)
	}
	switch p.Platform {
	case "EPay":
		if selected(id) && strconv.FormatInt(p.Id, 10) == os.Getenv("PPANEL_YIFUT_V1_ID") {
			return xerr.NewErrCode(xerr.PaymentMethodNotFound)
		}
	case "EPayV2":
		if !selected(id) || strconv.FormatInt(p.Id, 10) != os.Getenv("PPANEL_YIFUT_V2_ID") {
			return xerr.NewErrCode(xerr.PaymentMethodNotFound)
		}
		if _, e := Base(); e != nil {
			return xerr.NewErrCode(xerr.PaymentMethodNotFound)
		}
		if _, e := epayv2.Open(p.Config); e != nil {
			return xerr.NewErrCode(xerr.PaymentMethodNotFound)
		}
	}
	return nil
}

func Filter(ctx context.Context, list []*payment.Payment) []*payment.Payment {
	out := make([]*payment.Payment, 0, len(list))
	for _, p := range list {
		if p.Platform != "EPay" && p.Platform != "EPayV2" || Validate(ctx, p) == nil {
			out = append(out, p)
		}
	}
	return out
}
