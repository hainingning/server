package epayv2

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

type transport func(*http.Request) (*http.Response, error)

func (rt transport) RoundTrip(r *http.Request) (*http.Response, error) { return rt(r) }

func clients(t *testing.T) (*Client, *Client) {
	t.Helper()
	merchant, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	gateway, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	b64 := func(data []byte) []byte { return []byte(base64.StdEncoding.EncodeToString(data)) }
	cfg := Config{PID: "123", Type: "alipay", Channel: "7"}
	client, err := newClient(cfg, b64(x509.MarshalPKCS1PrivateKey(merchant)), b64(x509.MarshalPKCS1PublicKey(&gateway.PublicKey)))
	if err != nil {
		t.Fatal(err)
	}
	client.now = func() time.Time { return time.Unix(1800000000, 0) }
	return client, &Client{merchant: gateway, platform: &merchant.PublicKey, config: cfg, now: client.now}
}

func mockAPI(t *testing.T, c, gw *Client, reply func(string) map[string]string) {
	t.Helper()
	c.http.Transport = transport(func(req *http.Request) (*http.Response, error) {
		if req.Method != "POST" || req.URL.Host != "www.yifut.com" {
			t.Fatal("unexpected target")
		}
		if e := req.ParseForm(); e != nil {
			t.Fatal(e)
		}
		vals := map[string]string{}
		for k := range req.Form {
			vals[k] = req.Form.Get(k)
		}
		if gw.verify(vals) != nil {
			t.Fatal("bad merchant signature")
		}
		result := reply(req.URL.Path)
		signed, e := gw.sign(result)
		if e != nil {
			t.Fatal(e)
		}
		result["sign_type"] = "RSA"
		result["sign"] = signed.Get("sign")
		raw, _ := json.Marshal(result)
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(raw)))}, nil
	})
}

func TestSubmitAndVerify(t *testing.T) {
	c, gw := clients(t)
	if canonical(map[string]string{"z": "", "sign": "ignored", "a": "测试 +", "b": "0", "sign_type": "RSA"}) != "a=测试 +&b=0" {
		t.Fatal("canonicalization")
	}
	o := Order{"1234", 501}
	form, e := c.Submit(o, "测试", "https://a.example/notify", "https://a.example/return")
	if e != nil || form.Get("money") != "5.01" || form.Get("channel_id") != "7" {
		t.Fatal(e)
	}
	m := map[string]string{}
	for k := range form {
		m[k] = form.Get(k)
	}
	if gw.verify(m) != nil {
		t.Fatal("bad signature")
	}
	notice := map[string]string{"type": "alipay", "out_trade_no": "1234", "trade_no": "456", "trade_status": "TRADE_SUCCESS", "money": "5.01", "extra": "unknown"}
	v, _ := gw.sign(notice)
	notice["sign"] = v.Get("sign")
	notice["sign_type"] = "RSA"
	if c.VerifyNotice(notice, o) != nil || c.VerifyNotice(notice, Order{"bad", 501}) == nil || c.VerifyNotice(notice, Order{"1234", 500}) == nil {
		t.Fatal("incorrect order binding")
	}
	for k, bad := range map[string]string{"extra": "changed", "sign_type": "MD5", "sign": "broken", "pid": "999", "type": "wxpay"} {
		old := notice[k]
		notice[k] = bad
		if c.VerifyNotice(notice, o) == nil {
			t.Fatal(k)
		}
		notice[k] = old
	}
	c.now = func() time.Time { return time.Unix(1800000400, 0) }
	if c.VerifyNotice(notice, o) == nil {
		t.Fatal("stale timestamp")
	}
}

func TestQueryRequiresVerifiedSuccess(t *testing.T) {
	c, gw := clients(t)
	o := Order{"1234", 501}
	status, code := "0", "0"
	mockAPI(t, c, gw, func(path string) map[string]string {
		if path == "/api/merchant/info" {
			return map[string]string{"status": "1", "pay_status": "1", "code": "0"}
		}
		if path != "/api/pay/query" {
			t.Fatal(path)
		}
		return map[string]string{"code": code, "status": status, "type": "alipay", "out_trade_no": "1234", "trade_no": "456", "money": "5.01"}
	})
	if c.CheckMerchant(context.Background()) != nil {
		t.Fatal("merchant check")
	}
	for _, s := range []string{"0", "1", "2", "3", "4", ""} {
		status = s
		got, e := c.Query(context.Background(), o)
		if (e == nil) != (s == "0" || s == "1") || got.Paid != (s == "1") {
			t.Fatalf("status %q: %v %v", s, got, e)
		}
	}
	status, code = "1", "1"
	if _, e := c.Query(context.Background(), o); e == nil {
		t.Fatal("accepted V1 code")
	}
}

func TestPaymentTypeComesFromMethod(t *testing.T) {
	cfg, err := ParseConfig([]byte(`{"pid":"123","type":"wxpay"}`))
	if err != nil {
		t.Fatal(err)
	}
	c, _ := clients(t)
	c.config = cfg
	form, err := c.Submit(Order{Number: "test", Cents: 500}, "test", "https://example.test/notify", "https://example.test/return")
	if err != nil || form.Get("type") != "wxpay" {
		t.Fatal("wrong payment type")
	}
	if _, err := ParseConfig([]byte(`{"pid":"123","type":"pay&money=1"}`)); err == nil {
		t.Fatal("bad payment type accepted")
	}
}

func TestRejectUntrustedParameters(t *testing.T) {
	for _, raw := range []string{`{"code":0,"code":1}`, `{"code":[]}`, `{}{}`} {
		if _, e := fields([]byte(raw)); e == nil {
			t.Fatal(raw)
		}
	}
	if _, e := ParseConfig([]byte(`{"pid":"12","type":"alipay","private_key":"invalid"}`)); e == nil {
		t.Fatal("secret accepted")
	}
	if _, e := ParseConfig([]byte(`{"pid":"12","type":"alipay","url":"http://example.test"}`)); e == nil {
		t.Fatal("host override")
	}
}
