package adapter

import (
	"encoding/base64"
	"net/url"
	"strings"

	"gopkg.in/yaml.v3"
)

// An inert, display-only record. Never use a real host, user secret or token.
const noticeHost = "notice.invalid"
const noticePassword = "display-only"

func (c *Client) addBackupNotice(result string) string {
	name := c.BackupNotice
	for _, p := range c.Proxies {
		if p.Name == name {
			return result
		}
	}
	// A custom template may opt into rendering its own notice.
	if strings.Contains(c.ClientTemplate, ".BackupNotice") {
		return result
	}
	switch c.OutputFormat {
	case "base64", "json":
		// Older installations may label the plain URI template as JSON.
		// Require a list of proxy URIs, never append text to structured JSON.
		if !isProxyLinkList(result) {
			return result
		}
		auth := base64.RawURLEncoding.EncodeToString([]byte("aes-128-gcm:" + noticePassword))
		return strings.TrimRight(result, "\r\n") + "\nss://" + auth + "@" + noticeHost + ":1#" + url.PathEscape(name) + "\n"
	case "yaml":
		return c.clashNotice(result, name)
	default:
		return result
	}
}

func isProxyLinkList(result string) bool {
	found := false
	for _, line := range strings.Split(result, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "REMARKS=") || strings.HasPrefix(line, "STATUS=") {
			continue
		}
		scheme, _, ok := strings.Cut(line, "://")
		if !ok {
			return false
		}
		switch scheme {
		case "vless", "vmess", "ss", "ssr", "trojan", "hysteria", "hysteria2", "hy2", "tuic", "anytls", "socks", "socks5":
			found = true
		default:
			return false
		}
	}
	return found
}

func mapping(n *yaml.Node, key string) *yaml.Node {
	if n == nil || n.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		if n.Content[i].Value == key {
			return n.Content[i+1]
		}
	}
	return nil
}

func (c *Client) clashNotice(result, name string) string {
	var doc yaml.Node
	if yaml.Unmarshal([]byte(result), &doc) != nil || len(doc.Content) != 1 {
		return result
	}
	root := doc.Content[0]
	proxies, groups := mapping(root, "proxies"), mapping(root, "proxy-groups")
	if proxies == nil || proxies.Kind != yaml.SequenceNode || len(proxies.Content) == 0 {
		return result
	}
	real, standby := map[string]bool{}, map[string]bool{}
	for _, p := range c.Proxies {
		real[p.Name] = true
		standby[p.Name] = p.IsBackup
	}
	for _, p := range proxies.Content {
		if n := mapping(p, "name"); n != nil && n.Value == name {
			return result
		}
	}
	var notice yaml.Node
	if notice.Encode(map[string]any{"name": name, "type": "ss", "server": noticeHost, "port": 1, "cipher": "aes-128-gcm", "password": noticePassword}) != nil {
		return result
	}
	proxies.Content = append(proxies.Content, &notice)
	if groups != nil {
		for _, group := range groups.Content {
			kind, list := mapping(group, "type"), mapping(group, "proxies")
			if kind == nil || list == nil || list.Kind != yaml.SequenceNode || list.Anchor != "" {
				continue
			}
			hasPrimary, hasReal := false, false
			for _, v := range list.Content {
				if real[v.Value] {
					hasReal = true
					if !standby[v.Value] {
						hasPrimary = true
					}
				}
			}
			switch kind.Value {
			case "select":
				if hasReal {
					list.Content = append(list.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: name})
				}
			case "url-test", "fallback", "load-balance":
				// An Azure-only subscription must still have a usable non-empty group.
				if hasPrimary {
					keep := list.Content[:0]
					for _, v := range list.Content {
						if !standby[v.Value] {
							keep = append(keep, v)
						}
					}
					list.Content = keep
				}
			}
		}
	}
	rendered, err := yaml.Marshal(&doc)
	if err != nil {
		return result
	}
	return string(rendered)
}
