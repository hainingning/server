package adapter

import (
	"encoding/base64"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

const testNotice = "📢 说明勿选｜主线换 IP 后若超时，可切 Azure 备用｜每周期 2 GB，随套餐重置，不扣主流量"

func TestBackupLinkList(t *testing.T) {
	c := Client{BackupNotice: testNotice, OutputFormat: "base64", ClientTemplate: "vless://example#main\n", UserInfo: User{Password: "must-not-appear"}, Proxies: []Proxy{{Name: "main"}}}
	data, err := c.Build()
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := base64.StdEncoding.DecodeString(string(data))
	if err != nil {
		t.Fatal(err)
	}
	links := strings.Fields(string(decoded))
	if len(links) != 2 || strings.Contains(links[1], c.UserInfo.Password) {
		t.Fatalf("bad link list %s", decoded)
	}
	notice, err := url.Parse(links[1])
	if err != nil || notice.Fragment != testNotice || notice.Hostname() != noticeHost || notice.Port() != "1" {
		t.Fatal(notice, err)
	}
	c.BackupNotice = ""
	plain, _ := c.Build()
	if string(plain) != base64.StdEncoding.EncodeToString([]byte(c.ClientTemplate)) {
		t.Fatal("untouched plans changed")
	}
}

func TestBackupLegacyDefaultFormat(t *testing.T) {
	c := Client{BackupNotice: testNotice, OutputFormat: "json", Proxies: []Proxy{{Name: "Main"}}}
	raw := "REMARKS=demo\nSTATUS=Traffic: 1/10\n# usage\nvless://demo.invalid#Main\nvless://test.invalid#Azure\n"
	got := c.addBackupNotice(raw)
	if !strings.HasPrefix(got, raw) || strings.Count(got, noticeHost) != 1 {
		t.Fatalf("legacy URI list missing notice: %s", got)
	}
	for _, body := range []string{`{"url":"https://example.invalid"}`, "{\n \"url\": \"vless://test.invalid\"\n}", "# no servers", ""} {
		if c.addBackupNotice(body) != body {
			t.Fatal("non-list response changed")
		}
	}
}

func TestBackupClashManualOnly(t *testing.T) {
	for _, tt := range []struct{ list, wantAuto string }{{"main, Azure", "main"}, {"Azure", "Azure"}} {
		c := Client{BackupNotice: testNotice, OutputFormat: "yaml", Proxies: []Proxy{{Name: "main"}, {Name: "Azure", IsBackup: true}},
			ClientTemplate: `proxies:
  - {name: Azure, type: trojan}
proxy-groups:
  - {name: pick, type: select, proxies: [` + tt.list + `]}
  - {name: auto, type: url-test, proxies: [` + tt.list + `]}
  - {name: fallback, type: fallback, proxies: [` + tt.list + `]}
  - {name: load, type: load-balance, proxies: [` + tt.list + `]}
`}
		result, err := c.Build()
		if err != nil {
			t.Fatal(err)
		}
		var doc struct {
			Proxies []struct {
				Name   string
				Server string
			} `yaml:"proxies"`
			Groups []struct{ Proxies []string } `yaml:"proxy-groups"`
		}
		if err := yaml.Unmarshal(result, &doc); err != nil {
			t.Fatal(err)
		}
		if len(doc.Proxies) != 2 || doc.Proxies[1].Name != testNotice || doc.Proxies[1].Server != noticeHost {
			t.Fatalf("%s", result)
		}
		if len(doc.Groups) != 4 || strings.Join(doc.Groups[0].Proxies, ", ") != tt.list+", "+testNotice {
			t.Fatalf("manual: %s", result)
		}
		for _, g := range doc.Groups[1:] {
			if strings.Join(g.Proxies, ",") != tt.wantAuto {
				t.Fatalf("automatic: %s", result)
			}
		}
	}
}
func TestBackupBundledTemplates(t *testing.T) {
	// Exercise the templates actually shipped to new installations.
	raw, err := os.ReadFile("../initialize/migrate/database/mysql/02101_subscribe_application.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"Default", "Shadowrocket", "Clash"} {
		t.Run(name, func(t *testing.T) {
			for _, line := range strings.Split(string(raw), "\n") {
				if !strings.HasPrefix(line, "INSERT INTO") || !strings.Contains(line, "'"+name+"'") {
					continue
				}
				start := strings.Index(line, "{{- $GiB")
				format := "base64"
				if name == "Clash" {
					format = "yaml"
				}
				end := strings.Index(line, "', '"+format+"'")
				if start < 0 || end <= start {
					t.Fatal("template not found")
				}
				template, err := strconv.Unquote("\"" + strings.ReplaceAll(line[start:end], "''", "'") + "\"")
				if err != nil {
					t.Fatal(err)
				}
				c := Client{ClientTemplate: template, OutputFormat: format, BackupNotice: testNotice, UserInfo: User{ExpiredAt: time.Now(), Password: "test"}, Proxies: []Proxy{{Name: "Main", Type: "trojan", Server: "main.invalid", Port: 443}, {Name: "Azure", IsBackup: true, Type: "trojan", Server: "backup.invalid", Port: 443}}}
				result, err := c.Build()
				if err != nil {
					t.Fatal(err)
				}
				if format == "base64" {
					decoded, err := base64.StdEncoding.DecodeString(string(result))
					if err != nil || strings.Count(string(decoded), noticeHost) != 1 || !strings.Contains(string(decoded), url.PathEscape(testNotice)) {
						t.Fatalf("notice missing: %s; %v", decoded, err)
					}
				} else {
					var doc struct {
						Proxies []struct{ Name string } `yaml:"proxies"`
						Groups  []struct {
							Type    string
							Proxies []string
						} `yaml:"proxy-groups"`
					}
					if err := yaml.Unmarshal(result, &doc); err != nil {
						t.Fatal(err)
					}
					if len(doc.Proxies) != 3 || doc.Proxies[2].Name != testNotice {
						t.Fatalf("proxies: %+v", doc.Proxies)
					}
					for _, g := range doc.Groups {
						if g.Type == "url-test" && strings.Join(g.Proxies, ",") != "Main" {
							t.Fatalf("unexpected auto group: %+v", g)
						}
					}
				}
				return
			}
			t.Fatal("missing bundled template: " + name)
		})
	}
}
