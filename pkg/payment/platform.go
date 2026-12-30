package payment

import "github.com/perfect-panel/server/pkg/platform"

type Platform int

const (
	Stripe Platform = iota
	AlipayF2F
	EPay
	Balance
	EPayV2
	UNSUPPORTED Platform = -1
)

var platformNames = map[string]Platform{
	"Stripe":      Stripe,
	"AlipayF2F":   AlipayF2F,
	"EPay":        EPay,
	"EPayV2":      EPayV2,
	"balance":     Balance,
	"unsupported": UNSUPPORTED,
}

func (p Platform) String() string {
	for k, v := range platformNames {
		if v == p {
			return k
		}
	}
	return "unsupported"
}

// RequiresVerifiedClose keeps issued checkouts payable by provider callback
// until closure is proven, even after the customer requests cancellation.
func (p Platform) RequiresVerifiedClose() bool {
	return p == EPay || p == EPayV2
}

func ParsePlatform(s string) Platform {
	if p, ok := platformNames[s]; ok {
		return p
	}
	return UNSUPPORTED
}

// SupportedPlatformNames lists every platform that may be exposed for a new
// checkout. Keep this separate from GetSupportedPlatforms because balance is
// an internal checkout method rather than an administrator-configurable
// gateway.
func SupportedPlatformNames() []string {
	return []string{Stripe.String(), AlipayF2F.String(), EPay.String(), EPayV2.String(), Balance.String()}
}

func GetSupportedPlatforms() []platform.Info {
	return []platform.Info{
		{
			Platform:    Stripe.String(),
			PlatformURL: "https://stripe.com",
			PlatformFieldDescription: map[string]string{
				"public_key":     "Publishable key",
				"secret_key":     "Secret key",
				"webhook_secret": "Webhook secret",
				"payment":        "Payment Method, only supported card/alipay/wechat_pay",
			},
		},
		{
			Platform:    AlipayF2F.String(),
			PlatformURL: "https://alipay.com",
			PlatformFieldDescription: map[string]string{
				"app_id":       "App ID",
				"private_key":  "Private Key",
				"public_key":   "Public Key",
				"invoice_name": "Invoice Name",
				"sandbox":      "Sandbox Mode",
			},
		},
		{
			Platform:    EPay.String(),
			PlatformURL: "",
			PlatformFieldDescription: map[string]string{
				"pid":  "PID",
				"url":  "URL",
				"key":  "Key",
				"type": "Type",
			},
		},
		{
			Platform:    EPayV2.String(),
			PlatformURL: "https://www.yifut.com/doc/index.html",
			PlatformFieldDescription: map[string]string{
				"pid":        "Merchant ID",
				"type":       "Gateway payment type (e.g. alipay)",
				"channel_id": "Verified sub-channel ID (optional)",
			},
		},
	}
}
