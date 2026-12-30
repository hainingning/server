package portal

import (
	"bytes"
	"context"
	"html/template"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/perfect-panel/server/internal/logic/public/portal"
	"github.com/perfect-panel/server/internal/svc"
)

var payForm = template.Must(template.New("yifut").Parse(`<!doctype html><html lang="zh"><meta charset="utf-8"><title>易付通</title>
<form method="post" action="https://www.yifut.com/api/pay/submit">{{range $key, $values := .}}<input type="hidden" name="{{$key}}" value="{{index $values 0}}">{{end}}
<button type="submit">继续支付</button></form><script>document.forms[0].submit()</script></html>`))

// YifutRedirectHandler consumes an order-scoped, short-lived capability.
// @Summary Submit a single-use Yifut checkout
// @Tags user
// @Produce html
// @Param ticket query string true "Checkout ticket"
// @Success 200 {string} string "Payment form"
// @Failure 409 {string} string "Checkout unavailable"
// @Router /v1/public/portal/order/yifut [get]
func YifutRedirectHandler(s *svc.ServiceContext) app.HandlerFunc {
	return func(c context.Context, r *app.RequestContext) {
		r.Header("Cache-Control", "no-store")
		r.Header("Referrer-Policy", "no-referrer")
		r.Header("Content-Security-Policy", "default-src 'none'; script-src 'unsafe-inline'; form-action https://www.yifut.com; base-uri 'none'; frame-ancestors 'none'")
		fields, err := portal.YifutForm(c, s, r.Query("ticket"))
		var page bytes.Buffer
		if err != nil || payForm.Execute(&page, fields) != nil {
			r.String(409, "支付链接已失效或订单状态已变更，请返回原页面核对订单。")
			return
		}
		r.Data(200, "text/html; charset=utf-8", page.Bytes())
	}
}
