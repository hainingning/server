package portal

import (
	"context"
	"encoding/base64"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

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
