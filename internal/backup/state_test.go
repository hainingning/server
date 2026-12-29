package backup

import (
	"strings"
	"testing"
	"time"

	"github.com/perfect-panel/server/internal/model/dto"
	"github.com/perfect-panel/server/internal/model/entity/node"
	"github.com/perfect-panel/server/internal/model/entity/subscribe"
	"github.com/perfect-panel/server/internal/model/entity/user"
)

func TestIndependentTraffic(t *testing.T) {
	now := time.Unix(2000000000, 0)
	r := Rule{Enabled: true, LimitBytes: 2 << 30, Label: "Azure"}
	for _, tt := range []struct {
		name            string
		status          uint8
		main, extra     int64
		mainOK, extraOK bool
	}{
		{"both", 1, 0, 0, true, true},
		{"backup only before scan", 1, 100, 0, false, true},
		{"backup only after scan", 2, 100, 1, false, true},
		{"main only", 1, 90, 2 << 30, true, false},
		{"both exhausted", 2, 120, 2<<30 + 90, false, false},
		{"pending", 0, 0, 0, false, false},
		{"expired", 3, 0, 0, false, false},
		{"refunded", 4, 0, 0, false, false},
		{"paused", 5, 0, 0, false, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			sub := &user.Subscribe{Status: tt.status, Traffic: 100, Upload: tt.main, ExpireTime: time.Unix(0, 0)}
			state := Evaluate(sub, r, Usage{Download: tt.extra}, true, now)
			if state.MainOK != tt.mainOK || state.BackupOK != tt.extraOK {
				t.Fatalf("got %+v", state)
			}
			if (state.Notice() != "") != (tt.mainOK || tt.extraOK) {
				t.Fatal("unexpected notice")
			}
			if state.BackupOK && !strings.Contains(state.Notice(), "2 GB") {
				t.Fatal(state.Notice())
			}
		})
	}
	sub := &user.Subscribe{Status: 1}
	for _, expiry := range []time.Time{now, now.Add(-time.Second)} {
		sub.ExpireTime = expiry
		if s := Evaluate(sub, r, Usage{}, true, now); s.MainOK || s.BackupOK {
			t.Fatal("expired before scan")
		}
	}
	sub.ExpireTime = time.Time{}
	if s := Evaluate(sub, r, Usage{}, false, now); s.MainOK || s.BackupOK {
		t.Fatal("disabled account")
	}
	sub.StartTime = now.Add(time.Minute)
	if s := Evaluate(sub, r, Usage{}, true, now); s.MainOK || s.BackupOK {
		t.Fatal("future start")
	}
}

func TestRaiseBackupLimitDuringCycle(t *testing.T) {
	now := time.Unix(2000000000, 0)
	sub := &user.Subscribe{Status: user.SubscribeStatusActive, Traffic: 100 << 30, Download: 5 << 30}
	rule := Rule{PlanID: 7, Enabled: true, ServerID: 2, NodeIDs: []int64{10}, Label: "Azure", LimitBytes: 2 << 30, Version: 1}
	usage := Usage{CycleNo: 3, Upload: 1 << 30, Download: 1 << 30}
	if before := Evaluate(sub, rule, usage, true, now); !before.MainOK || before.BackupOK {
		t.Fatalf("expected only main traffic at the old limit: %+v", before)
	}
	req := rule.DTO()
	req.LimitBytes = 10 << 30
	raised, err := nextRule(rule, req)
	if err != nil {
		t.Fatal(err)
	}
	after := Evaluate(sub, raised, usage, true, now)
	if !after.MainOK || !after.BackupOK || after.Usage != usage || after.Rule.LimitBytes-after.Usage.Used() != 8<<30 {
		t.Fatalf("expected 8 GB left in the same cycle: %+v", after)
	}
	if !strings.Contains(after.Notice(), "每周期 10 GB") {
		t.Fatal(after.Notice())
	}
	usage.Download += 8 << 30
	if full := Evaluate(sub, raised, usage, true, now); !full.MainOK || full.BackupOK {
		t.Fatalf("expected only main traffic at the new limit: %+v", full)
	}
}

func TestBackupNoticeExplainsWhenToSwitch(t *testing.T) {
	s := State{MainOK: true, BackupOK: true, Rule: Rule{Enabled: true, Label: "Azure", LimitBytes: 2 << 30}}
	if got := s.Notice(); got != "📢 说明勿选｜主线换 IP 后若超时，可切 Azure 备用｜每周期 2 GB，随套餐重置，不扣主流量" {
		t.Fatal(got)
	}
	s.Rule.Label, s.Rule.LimitBytes = "备用 A", 3<<29
	if got := s.Notice(); !strings.Contains(got, "备用 A") || !strings.Contains(got, "1.5 GB") {
		t.Fatal(got)
	}
	s.BackupOK = false
	if got := s.Notice(); !strings.Contains(got, "暂不可用") || strings.Contains(got, "可切") {
		t.Fatal(got)
	}
	s.Usage.Download = s.Rule.LimitBytes
	if got := s.Notice(); !strings.Contains(got, "已用尽") || strings.Contains(got, "可切") {
		t.Fatal(got)
	}
}

func TestChangingRulesAndMatching(t *testing.T) {
	req := &dto.BackupRule{ServerID: 2, NodeIDs: []int64{10, 10}, Enabled: true, Label: "Azure", LimitBytes: 2 << 30}
	r, err := nextRule(Rule{}, req)
	if err != nil || len(r.NodeIDs) != 1 || r.RetiredIDs == nil {
		t.Fatal(r, err)
	}
	if _, err := nextRule(r, req); err == nil {
		t.Fatal("stale version accepted")
	}
	unchanged, err := nextRule(r, nil)
	if err != nil || !unchanged.Enabled || unchanged.Version != 1 {
		t.Fatal("missing request changed rule")
	}
	yes := true
	n := &node.Node{Id: 10, Enabled: &yes, ServerId: 2, Protocol: "vless", Tags: "hk,us", Server: &node.Server{Protocols: `[{"type":"vless","enable":true}]`}}
	if !r.Matches(n) || !Regular(&subscribe.Subscribe{NodeTags: "us"}, n) || Regular(&subscribe.Subscribe{}, n) {
		t.Fatal("incorrect matching")
	}
	n.Server.Protocols = `[{"type":"vless","enable":false}]`
	if r.Matches(n) {
		t.Fatal("disabled protocol")
	}
	req.Version = 1
	req.ServerID = 3
	moved, err := nextRule(r, req)
	if err != nil || !moved.Reserved(2) || !moved.Reserved(3) || moved.Reserved(1) {
		t.Fatal(moved, err)
	}
	off, err := nextRule(moved, &dto.BackupRule{Version: 2})
	if err != nil || off.Enabled || !off.Reserved(3) {
		t.Fatal(off, err)
	}
	req.Version = 3
	req.Label = "line\nbreak"
	if _, err := nextRule(off, req); err == nil {
		t.Fatal("unsafe label")
	}
}
