package portal

import (
	"context"
	"encoding/base64"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/perfect-panel/server/internal/model/entity/order"
	"github.com/perfect-panel/server/internal/model/entity/payment"
	"github.com/redis/go-redis/v9"
)

func TestYifutZeroPayableUsesOnlyReservedCredit(t *testing.T) {
	o := &order.Order{OrderNo: "gift", Method: "EPayV2", PaymentId: 11, UserId: 10, Status: 1, Type: 4, GiftAmount: 500}
	store := &balancePaymentStore{orders: &balancePaymentOrderRepo{order: o}}
	l := newBalancePaymentLogic(t, store)
	p := &payment.Payment{Id: 11, Platform: "EPayV2"}
	if _, err := l.yifutCheckout(o, p); err == nil || o.Status != 1 {
		t.Fatal("zero recharge accepted")
	}
	o.Type = 2
	got, err := l.yifutCheckout(o, p)
	if err != nil || got.Type != "balance" || o.Status != 2 || o.GiftAmount != 500 {
		t.Fatalf("gift-only renewal: %v %+v", err, o)
	}
	if _, err = l.yifutCheckout(o, p); err == nil {
		t.Fatal("duplicate activation")
	}
}

func TestYifutTicketSingleUseAndExpiry(t *testing.T) {
	ctx := context.Background()
	mr := miniredis.RunT(t)
	c := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	defer c.Close()
	token := base64.RawURLEncoding.EncodeToString(make([]byte, 32))
	put := func() {
		if e := c.Set(ctx, ticketPrefix+token, "order", 2*time.Minute).Err(); e != nil {
			t.Fatal(e)
		}
	}
	put()
	if _, err := consumeTicket(ctx, c, "bad"); err == nil {
		t.Fatal("malformed token")
	}
	if no, err := consumeTicket(ctx, c, token); err != nil || no != "order" {
		t.Fatal("valid token rejected")
	}
	if _, err := consumeTicket(ctx, c, token); err == nil {
		t.Fatal("replayed token accepted")
	}
	put()
	mr.FastForward(3 * time.Minute)
	if _, err := consumeTicket(ctx, c, token); err == nil {
		t.Fatal("expired token accepted")
	}
}
