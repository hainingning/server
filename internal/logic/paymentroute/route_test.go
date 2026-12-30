package paymentroute

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"

	"github.com/perfect-panel/server/internal/model/dto"
	"github.com/perfect-panel/server/internal/model/entity/order"
	"github.com/perfect-panel/server/internal/model/entity/payment"
	"github.com/perfect-panel/server/pkg/tool"
)

func TestDisabledMethodVisibleInOrderDetail(t *testing.T) {
	off := false
	src := &order.Details{Payment: &payment.Payment{Id: 23, Enable: &off}}
	var dst dto.OrderDetail
	tool.DeepCopy(&dst, src)
	if dst.Payment.Enable == nil || *dst.Payment.Enable {
		t.Fatal("order lost payment switch")
	}
}

func TestPaymentSwitchIsIndependentOfChannelID(t *testing.T) {
	dir := t.TempDir()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	platform, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	for name, der := range map[string][]byte{
		"PPANEL_YIFUT_PRIVATE_KEY_FILE":  x509.MarshalPKCS1PrivateKey(key),
		"PPANEL_YIFUT_PLATFORM_KEY_FILE": x509.MarshalPKCS1PublicKey(&platform.PublicKey),
	} {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(base64.StdEncoding.EncodeToString(der)), 0600); err != nil {
			t.Fatal(err)
		}
		t.Setenv(name, path)
	}
	t.Setenv("PPANEL_YIFUT_PID", "123")
	on, off := true, false
	v1 := &payment.Payment{Id: 21, Platform: "EPay", Enable: &on}
	v2 := &payment.Payment{Id: 37, Platform: "EPayV2", Enable: &on, Domain: "https://example.test:8443/", Config: `{"pid":"123","type":"alipay"}`}
	other := &payment.Payment{Id: 50, Platform: "balance", Enable: &on}
	all := []*payment.Payment{nil, v1, v2, other, {Platform: "unknown", Enable: &on}}
	if got := Filter(all, "CNY"); len(got) != 3 || got[0] != v1 || got[1] != v2 || got[2] != other {
		t.Fatal("enabled channels must coexist in the configured order")
	}
	v1.Enable = &off
	if got := Filter(all, "CNY"); len(got) != 2 || got[0] != v2 || Validate(v1, "CNY") == nil {
		t.Fatal("disabled V1 must be unavailable in both list and order creation")
	}
	v2.Id = 52
	if Validate(v2, "CNY") != nil || Validate(v2, "USD") == nil {
		t.Fatal("V2 depends on valid settings, not the channel ID")
	}
	v1.Enable, v2.Enable = &on, &off
	if got := Filter(all, "CNY"); len(got) != 2 || got[0] != v1 || Validate(v2, "CNY") == nil {
		t.Fatal("disabled V2 must not suppress V1")
	}
	v2.Enable = &on
	t.Setenv("PPANEL_YIFUT_PID", "456")
	if Validate(v2, "CNY") == nil || Validate(v1, "CNY") != nil {
		t.Fatal("wrong merchant must only reject the affected channel")
	}
}

func TestPaymentOrigin(t *testing.T) {
	if got, err := Origin("https://example.test:8443/"); err != nil || got != "https://example.test:8443" {
		t.Fatal("expected configured HTTPS origin including port")
	}
	for _, domain := range []string{"", "http://example.test", "https://bad@example.test", "https://example.test/path", "https://example.test?x", "https://example.test#fragment"} {
		if _, err := Origin(domain); err == nil {
			t.Fatalf("invalid origin accepted: %q", domain)
		}
	}
}
