package paymentroute

import (
	"github.com/perfect-panel/server/internal/model/entity/payment"
	"testing"
)

func TestYifutRoutingOnlyAffectsSelectedUsersAndChannel(t *testing.T) {
	on := true
	p := &payment.Payment{Id: 1, Platform: "EPay", Enable: &on}
	t.Setenv("PPANEL_YIFUT_V1_ID", "1")
	t.Setenv("PPANEL_YIFUT_V2_ID", "2")
	t.Setenv("PPANEL_YIFUT_NEW_USERS", "")
	if ForUser(7, p) != nil {
		t.Fatal("default must preserve V1")
	}
	t.Setenv("PPANEL_YIFUT_NEW_USERS", "7, 9")
	if ForUser(7, p) == nil || ForUser(8, p) != nil || ForUser(0, p) != nil {
		t.Fatal("incorrect rollout")
	}
	p.Id = 3
	if ForUser(7, p) != nil {
		t.Fatal("unrelated gateway was hidden")
	}
	p.Id = 2
	p.Platform = "EPayV2"
	t.Setenv("PPANEL_YIFUT_SITE", "https://example.test/path")
	if ForUser(7, p) == nil || ForUser(8, p) == nil {
		t.Fatal("invalid or unauthorized V2 accepted")
	}
	t.Setenv("PPANEL_YIFUT_SITE", "https://example.test/")
	if origin, e := Base(); e != nil || origin != "https://example.test" {
		t.Fatal("bad origin")
	}
	t.Setenv("PPANEL_YIFUT_V2_ID", "1")
	if selected(7) {
		t.Fatal("conflicting IDs")
	}
}
