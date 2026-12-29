package backup

import (
	"strings"
	"time"

	"github.com/perfect-panel/server/internal/model/dto"
	"github.com/perfect-panel/server/internal/model/entity/node"
	"github.com/perfect-panel/server/internal/model/entity/subscribe"
	"github.com/perfect-panel/server/internal/model/entity/user"
	"github.com/perfect-panel/server/pkg/orm"
	"github.com/perfect-panel/server/pkg/tool"
	"gorm.io/gorm"
)

// ClientNodes is shared by subscription downloads, public node lists and Edge.
// Empty ordinary bindings mean no ordinary nodes, not every enabled node.
func (s State) ClientNodes(db *gorm.DB, plan *subscribe.Subscribe) ([]*node.Node, error) {
	var normal []*node.Node
	if s.MainOK && (plan.Nodes != "" || plan.NodeTags != "") {
		var candidates []*node.Node
		bindings := db.Where("id IN ?", tool.StringToInt64Slice(plan.Nodes))
		if plan.NodeTags != "" {
			bindings = bindings.Or(orm.CommaSeparatedContains("tags", strings.Split(plan.NodeTags, ","))(db))
		}
		if err := db.Preload("Server").Where("enabled = ?", true).Where(bindings).Order("sort,id").Find(&candidates).Error; err != nil {
			return nil, err
		}
		for _, n := range candidates {
			if Regular(plan, n) && Supports(n.Server, n.Protocol) {
				normal = append(normal, n)
			}
		}
	}
	return s.Nodes(db, normal)
}

// Attach only user-facing balances. A rule's internal server/node IDs must not
// leak through the shared public subscription DTO.
func Attach(db *gorm.DB, items []dto.UserSubscribe, now time.Time) error {
	if len(items) == 0 {
		return nil
	}
	var plans []int64
	for _, item := range items {
		plans = append(plans, item.SubscribeId)
	}
	rules, err := Rules(db, plans...)
	if err != nil || len(rules) == 0 {
		return err
	}
	var ids []int64
	for _, item := range items {
		if rules[item.SubscribeId].Enabled {
			ids = append(ids, item.Id)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	var subs []*user.Subscribe
	if err := db.Where("id IN ?", ids).Find(&subs).Error; err != nil {
		return err
	}
	states, err := States(db, subs, rules, now)
	if err != nil {
		return err
	}
	available, err := availablePlans(db, rules)
	if err != nil {
		return err
	}
	byID := make(map[int64]*user.Subscribe, len(subs))
	for _, s := range subs {
		byID[s.Id] = s
	}
	for i := range items {
		item := &items[i]
		state, ok := states[item.Id]
		if !ok {
			continue
		}
		s := byID[item.Id]
		if item.UserId != s.UserId || item.SubscribeId != s.SubscribeId {
			continue
		}
		item.Upload, item.Download, item.Traffic, item.Status = s.Upload, s.Download, s.Traffic, s.Status
		if Expired(s, now) && (s.Status == user.SubscribeStatusActive || s.Status == user.SubscribeStatusFinished) {
			item.Status = user.SubscribeStatusExpired
		}
		state.BackupOK = state.BackupOK && available[s.SubscribeId]
		if s.Status == user.SubscribeStatusActive && Exhausted(s) && item.Status != user.SubscribeStatusExpired {
			item.Status = user.SubscribeStatusFinished
		}
		item.MainAvailable = &state.MainOK
		used := state.Usage.Used()
		item.Backup = &dto.BackupUsage{Label: state.Rule.Label, LimitBytes: state.Rule.LimitBytes, UsedBytes: used, RemainingBytes: max(0, state.Rule.LimitBytes-used), Available: state.BackupOK}
	}
	return nil
}

// Quota alone is not enough when every selected ingress has been disabled,
// deleted or moved. Resolve this in a single batch for the dashboard.
func availablePlans(db *gorm.DB, rules map[int64]Rule) (map[int64]bool, error) {
	var ids []int64
	for _, r := range rules {
		if r.Enabled {
			ids = append(ids, r.NodeIDs...)
		}
	}
	result := make(map[int64]bool)
	if len(ids) == 0 {
		return result, nil
	}
	var nodes []*node.Node
	if err := db.Preload("Server").Where("enabled = ? AND id IN ?", true, ids).Find(&nodes).Error; err != nil {
		return nil, err
	}
	for id, r := range rules {
		for _, n := range nodes {
			if r.Matches(n) {
				result[id] = true
				break
			}
		}
	}
	return result, nil
}
