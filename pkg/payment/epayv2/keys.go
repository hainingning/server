package epayv2

import (
	"bytes"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

const Origin = "https://www.yifut.com"

var (
	ErrConfig  = errors.New("EPayV2 configuration unavailable")
	ErrInvalid = errors.New("invalid EPayV2 message")
	ErrUnknown = errors.New("EPayV2 result unconfirmed")
)

type Config struct {
	PID     string `json:"pid"`
	Type    string `json:"type"`
	Channel string `json:"channel_id,omitempty"`
}

func number(s string) bool {
	n, e := strconv.ParseUint(s, 10, 64)
	return e == nil && n > 0 && strconv.FormatUint(n, 10) == s
}

var paymentType = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)

func ParseConfig(data []byte) (Config, error) {
	var c Config
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if !json.Valid(data) || d.Decode(&c) != nil || !number(c.PID) || !paymentType.MatchString(c.Type) || (c.Channel != "" && !number(c.Channel)) {
		return Config{}, ErrConfig
	}
	return c, nil
}

type Client struct {
	config   Config
	merchant *rsa.PrivateKey
	platform *rsa.PublicKey
	now      func() time.Time
	http     *http.Client
}

// One deployment, one merchant. Admin-controlled fields cannot choose a file, host or signing identity.
func Open(data string) (*Client, error) {
	cfg, e := ParseConfig([]byte(data))
	if e != nil || cfg.PID != os.Getenv("PPANEL_YIFUT_PID") {
		return nil, ErrConfig
	}
	priv, e := os.ReadFile(os.Getenv("PPANEL_YIFUT_PRIVATE_KEY_FILE"))
	if e != nil {
		return nil, ErrConfig
	}
	pub, e := os.ReadFile(os.Getenv("PPANEL_YIFUT_PLATFORM_KEY_FILE"))
	if e != nil {
		return nil, ErrConfig
	}
	return newClient(cfg, priv, pub)
}

func decodeKey(b []byte) []byte {
	if block, rest := pem.Decode(b); block != nil && len(bytes.TrimSpace(rest)) == 0 {
		return block.Bytes
	}
	v, e := base64.StdEncoding.DecodeString(strings.TrimSpace(string(b)))
	if e != nil {
		return nil
	}
	return v
}

func newClient(cfg Config, priv, pub []byte) (*Client, error) {
	privateDER, publicDER := decodeKey(priv), decodeKey(pub)
	key, err := x509.ParsePKCS1PrivateKey(privateDER)
	if err != nil {
		raw, _ := x509.ParsePKCS8PrivateKey(privateDER)
		key, _ = raw.(*rsa.PrivateKey)
	}
	platform, err := x509.ParsePKCS1PublicKey(publicDER)
	if err != nil {
		raw, _ := x509.ParsePKIXPublicKey(publicDER)
		platform, _ = raw.(*rsa.PublicKey)
	}
	if key == nil || platform == nil || key.N.BitLen() < 2048 || platform.N.BitLen() < 2048 || key.Validate() != nil || key.PublicKey.Equal(platform) {
		return nil, ErrConfig
	}
	return &Client{config: cfg, merchant: key, platform: platform, now: time.Now, http: &http.Client{
		Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

// Sign original scalar values in ASCII key order, before form encoding.
// Preserve extra signed fields when the provider extends its callback schema.
func canonical(m map[string]string) string {
	keys := make([]string, 0, len(m))
	for k, v := range m {
		if k != "sign" && k != "sign_type" && v != "" {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+"="+m[k])
	}
	return strings.Join(parts, "&")
}

func (c *Client) sign(m map[string]string) (url.Values, error) {
	m["pid"] = c.config.PID
	m["timestamp"] = strconv.FormatInt(c.now().Unix(), 10)
	digest := sha256.Sum256([]byte(canonical(m)))
	sig, err := rsa.SignPKCS1v15(rand.Reader, c.merchant, crypto.SHA256, digest[:])
	if err != nil {
		return nil, ErrInvalid
	}
	v := url.Values{}
	for k, s := range m {
		if s != "" {
			v.Set(k, s)
		}
	}
	v.Set("sign_type", "RSA")
	v.Set("sign", base64.StdEncoding.EncodeToString(sig))
	return v, nil
}

func (c *Client) verify(m map[string]string) error {
	ts, e := strconv.ParseInt(m["timestamp"], 10, 64)
	if e != nil || len(m["timestamp"]) != 10 || m["sign_type"] != "RSA" {
		return ErrInvalid
	}
	delta := c.now().Sub(time.Unix(ts, 0))
	if delta < -5*time.Minute || delta > 5*time.Minute {
		return ErrInvalid
	}
	sig, e := base64.StdEncoding.DecodeString(m["sign"])
	if e != nil {
		return ErrInvalid
	}
	hash := sha256.Sum256([]byte(canonical(m)))
	if rsa.VerifyPKCS1v15(c.platform, crypto.SHA256, hash[:], sig) != nil {
		return ErrInvalid
	}
	return nil
}
