package epayv2

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/perfect-panel/server/pkg/payment"
)

type Order struct {
	Number string
	Cents  int64
}

type Result struct {
	Paid    bool
	TradeNo string
}

func (c *Client) Submit(o Order, name, notify, ret string) (url.Values, error) {
	if o.Cents <= 0 || o.Number == "" || name == "" || notify == "" || ret == "" {
		return nil, ErrInvalid
	}
	return c.sign(map[string]string{
		"type": c.config.Type, "channel_id": c.config.Channel, "out_trade_no": o.Number,
		"money": fmt.Sprintf("%d.%02d", o.Cents/100, o.Cents%100),
		"name":  name, "notify_url": notify, "return_url": ret,
	})
}

// Preserve number spelling and reject duplicate or non-scalar fields before verification.
func fields(raw []byte) (map[string]string, error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if t, e := d.Token(); e != nil || t != json.Delim('{') {
		return nil, ErrInvalid
	}
	m := map[string]string{}
	for d.More() {
		key, e := d.Token()
		k, ok := key.(string)
		if !ok || e != nil || k == "" {
			return nil, ErrInvalid
		}
		if _, dup := m[k]; dup {
			return nil, ErrInvalid
		}
		val, e := d.Token()
		if e != nil {
			return nil, ErrInvalid
		}
		switch v := val.(type) {
		case string:
			m[k] = v
		case json.Number:
			m[k] = v.String()
		case nil:
			m[k] = ""
		default:
			return nil, ErrInvalid
		}
	}
	if t, e := d.Token(); e != nil || t != json.Delim('}') {
		return nil, ErrInvalid
	}
	if _, e := d.Token(); e != io.EOF {
		return nil, ErrInvalid
	}
	return m, nil
}

func (c *Client) post(ctx context.Context, path string, params map[string]string) (map[string]string, error) {
	form, e := c.sign(params)
	if e != nil {
		return nil, e
	}
	req, e := http.NewRequestWithContext(ctx, http.MethodPost, Origin+path, strings.NewReader(form.Encode()))
	if e != nil {
		return nil, ErrInvalid
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, e := c.http.Do(req)
	if e != nil {
		return nil, ErrUnknown
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, ErrUnknown
	}
	raw, e := io.ReadAll(io.LimitReader(res.Body, 65537))
	if e != nil || len(raw) > 65536 {
		return nil, ErrUnknown
	}
	m, e := fields(raw)
	if e != nil || c.verify(m) != nil {
		return nil, ErrInvalid
	}
	if m["code"] != "0" {
		return nil, ErrUnknown
	}
	return m, nil
}

func (c *Client) CheckMerchant(ctx context.Context) error {
	m, e := c.post(ctx, "/api/merchant/info", map[string]string{})
	if e != nil {
		return e
	}
	if m["pid"] != c.config.PID || m["status"] != "1" || m["pay_status"] != "1" {
		return ErrInvalid
	}
	return nil
}

func (c *Client) matches(m map[string]string, o Order) bool {
	amount, e := payment.ParseAmount(m["money"])
	return e == nil && amount > 0 && amount == o.Cents && o.Number != "" && m["out_trade_no"] == o.Number && m["pid"] == c.config.PID && m["type"] == c.config.Type
}

func (c *Client) Query(ctx context.Context, o Order) (Result, error) {
	m, e := c.post(ctx, "/api/pay/query", map[string]string{"out_trade_no": o.Number})
	if e != nil {
		return Result{}, e
	}
	if !c.matches(m, o) {
		return Result{}, ErrInvalid
	}
	switch m["status"] {
	case "0":
		return Result{TradeNo: m["trade_no"]}, nil
	case "1":
		if m["trade_no"] != "" {
			return Result{Paid: true, TradeNo: m["trade_no"]}, nil
		}
	}
	return Result{}, ErrUnknown
}

func (c *Client) VerifyNotice(m map[string]string, o Order) error {
	if c.verify(m) != nil || !c.matches(m, o) || m["trade_status"] != "TRADE_SUCCESS" || m["trade_no"] == "" {
		return ErrInvalid
	}
	return nil
}
