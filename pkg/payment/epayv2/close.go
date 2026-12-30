package epayv2

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"os"
	"strconv"
)

// Closing is a separate capability, never implied by V2 collection or "alipay".
// Only opt in after the merchant has verified finality on the pinned sub-channel.
func (c *Client) CanClose(id int64, automatic bool) bool {
	return id > 0 && os.Getenv("PPANEL_YIFUT_V2_ID") == strconv.FormatInt(id, 10) &&
		os.Getenv("PPANEL_YIFUT_CLOSE_ENABLED") == "true" &&
		c.config.Channel != "" && c.config.Channel == os.Getenv("PPANEL_YIFUT_CLOSE_CHANNEL_ID") &&
		(!automatic || os.Getenv("PPANEL_YIFUT_AUTO_CLOSE") == "true")
}

func fingerprint(s string) string {
	digest := sha256.Sum256([]byte(s))
	return base64.RawURLEncoding.EncodeToString(digest[:])
}

// Store the binding at issuance, not when deciding whether an old order can be closed.
func (c *Client) Binding() string {
	return fingerprint(c.config.PID + ":" + c.config.Type + ":" + c.config.Channel)
}

// The close response may not echo any order identifiers. It is only a receipt
// for this synchronous request, never proof by itself that funds were not taken.
func (c *Client) Close(ctx context.Context, o Order, trade string) (string, error) {
	if o.Number == "" || trade == "" || o.Cents <= 0 || c.config.Channel == "" {
		return "", ErrInvalid
	}
	m, e := c.post(ctx, "/api/pay/close", map[string]string{"out_trade_no": o.Number})
	if e != nil {
		return "", e
	}
	if m["pid"] != "" && m["pid"] != c.config.PID || m["out_trade_no"] != "" && m["out_trade_no"] != o.Number || m["trade_no"] != "" && m["trade_no"] != trade {
		return "", ErrInvalid
	}
	return fingerprint(m["sign"]), nil
}
