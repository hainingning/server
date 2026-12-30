package portal

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"net/url"
	"strconv"
	"time"

	"github.com/perfect-panel/server/internal/logic/paymentroute"
	"github.com/perfect-panel/server/internal/model/dto"
	"github.com/perfect-panel/server/internal/model/entity/order"
	"github.com/perfect-panel/server/internal/model/entity/payment"
	"github.com/perfect-panel/server/internal/model/entity/user"
	"github.com/perfect-panel/server/internal/report"
	"github.com/perfect-panel/server/internal/repository"
	"github.com/perfect-panel/server/internal/svc"
	"github.com/perfect-panel/server/pkg/payment/epayv2"
	"github.com/perfect-panel/server/pkg/xerr"
	"github.com/redis/go-redis/v9"
)

type TicketStore interface {
	SetNX(context.Context, string, interface{}, time.Duration) *redis.BoolCmd
}

const ticketPrefix = "payment:yifut:redirect:"

func apiBase(base string) string {
	if report.IsGatewayMode() {
		return base + "/api"
	}
	return base
}

// The public checkout handler has already authenticated the order owner.
// Do not use a caller-supplied return URL or forward a login token to the gateway.
func (l *PurchaseCheckoutLogic) yifutCheckout(o *order.Order, p *payment.Payment) (*dto.CheckoutOrderResponse, error) {
	if p.Id != o.PaymentId || p.Platform != "EPayV2" || o.Method != p.Platform || o.UserId <= 0 {
		return nil, xerr.NewErrCode(xerr.PaymentMethodNotFound)
	}
	// Gift credit has already been reserved. Never turn a zero-amount
	// recharge, or an order with an external payment snapshot, into credit.
	if o.Amount == 0 && o.Type >= 1 && o.Type <= 3 && o.PaymentCurrency == "" && o.TradeNo == "" {
		if err := l.balancePayment(&user.User{Id: o.UserId}, o); err != nil {
			return nil, err
		}
		return &dto.CheckoutOrderResponse{Type: "balance"}, nil
	}
	base, e := paymentroute.Base()
	if e != nil || l.deps.YifutTickets == nil || o.Amount <= 0 || l.deps.Config.CurrencyUnit != "CNY" {
		return nil, xerr.NewErrCode(xerr.PaymentMethodNotFound)
	}
	if _, e = epayv2.Open(p.Config); e != nil {
		return nil, xerr.NewErrCode(xerr.PaymentMethodNotFound)
	}
	var buf [32]byte
	if _, e = rand.Read(buf[:]); e != nil {
		return nil, e
	}
	ticket := base64.RawURLEncoding.EncodeToString(buf[:])
	ok, e := l.deps.YifutTickets.SetNX(l.ctx, ticketPrefix+ticket, o.OrderNo, 2*time.Minute).Result()
	if e != nil || !ok {
		return nil, xerr.NewErrCode(xerr.ERROR)
	}
	return &dto.CheckoutOrderResponse{Type: "url", CheckoutUrl: apiBase(base) + "/v1/public/portal/order/yifut?ticket=" + ticket}, nil
}

// Consume the capability once, then serialize issuance against local/remote cancellation.
// No gateway call occurs in this transaction; the browser posts the signed form afterwards.
func YifutForm(ctx context.Context, svcCtx *svc.ServiceContext, ticket string) (url.Values, error) {
	no, e := consumeTicket(ctx, svcCtx.Redis, ticket)
	if e != nil {
		return nil, e
	}
	return paymentForm(ctx, svcCtx, no)
}

func consumeTicket(ctx context.Context, client *redis.Client, ticket string) (string, error) {
	decoded, e := base64.RawURLEncoding.DecodeString(ticket)
	if e != nil || len(decoded) != 32 {
		return "", epayv2.ErrInvalid
	}
	no, e := client.GetDel(ctx, ticketPrefix+ticket).Result()
	if e != nil || no == "" {
		return "", epayv2.ErrInvalid
	}
	return no, nil
}

func paymentForm(ctx context.Context, svcCtx *svc.ServiceContext, no string) (url.Values, error) {
	base, e := paymentroute.Base()
	if e != nil {
		return nil, e
	}
	var values url.Values
	e = svcCtx.Store.InTx(ctx, func(tx repository.Store) error {
		o, err := tx.Order().FindOneByOrderNoForUpdate(ctx, no)
		if err != nil {
			return err
		}
		if o.Status != 1 || o.Method != "EPayV2" || o.UserId <= 0 || o.Amount <= 0 || svcCtx.Config.Currency.Unit != "CNY" {
			return epayv2.ErrInvalid
		}
		review, err := repository.LockReview(ctx, tx, o.Id)
		if err != nil {
			return err
		}
		if review.State != "" && review.State != "issued" {
			return epayv2.ErrInvalid
		}
		if o.PaymentCurrency != "" && (o.PaymentCurrency != "CNY" || o.PaymentAmount != o.Amount) {
			return epayv2.ErrInvalid
		}
		p, err := tx.Payment().FindOne(ctx, o.PaymentId)
		if err != nil || p.Platform != o.Method || p.Id != o.PaymentId || p.Enable == nil || !*p.Enable || p.Token == "" {
			return epayv2.ErrConfig
		}
		client, err := epayv2.Open(p.Config)
		if err != nil {
			return err
		}
		if o.PaymentCurrency == "" {
			ok, e := tx.Order().UpdatePaymentExpectation(ctx, no, o.Amount, "CNY")
			if e != nil {
				return e
			}
			if !ok {
				return epayv2.ErrInvalid
			}
		}
		if review.State == "issued" && review.Evidence != client.Binding() {
			return epayv2.ErrInvalid
		}
		review.State = "issued"
		review.Evidence = client.Binding()
		if err = review.Save(ctx, tx); err != nil {
			return err
		}
		ret := base + "/#/payment?payment_return=1&order_no=" + url.QueryEscape(strconv.Quote(no))
		notify := apiBase(base) + "/v1/notify/EPayV2/" + url.PathEscape(p.Token)
		values, err = client.Submit(epayv2.Order{Number: no, Cents: o.Amount}, svcCtx.Config.Site.SiteName, notify, ret)
		return err
	})
	return values, e
}
