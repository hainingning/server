package backup

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/perfect-panel/server/internal/model/dto"
	"github.com/perfect-panel/server/internal/model/entity/node"
	"github.com/perfect-panel/server/internal/model/entity/subscribe"
	"github.com/perfect-panel/server/pkg/xerr"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var labelPattern = regexp.MustCompile(`^[\p{L}\p{N} ._-]{1,32}$`)

func (r Rule) DTO() *dto.BackupRule {
	if r.PlanID == 0 {
		return nil
	}
	return &dto.BackupRule{Enabled: r.Enabled, Label: r.Label, ServerID: r.ServerID, NodeIDs: r.NodeIDs, LimitBytes: r.LimitBytes, Version: r.Version}
}

func Regular(p *subscribe.Subscribe, n *node.Node) bool {
	if slices.Contains(strings.Split(p.Nodes, ","), strconv.FormatInt(n.Id, 10)) {
		return true
	}
	tags := strings.Split(p.NodeTags, ",")
	for _, tag := range strings.Split(n.Tags, ",") {
		if tag != "" && slices.Contains(tags, tag) {
			return true
		}
	}
	return false
}

func invalid(msg string) error { return xerr.NewErrCodeMsg(xerr.InvalidParams, msg) }

func nextRule(r Rule, req *dto.BackupRule) (Rule, error) {
	if req == nil {
		return r, nil
	}
	if req.Version != r.Version {
		return r, invalid("BACKUP_RULE_CHANGED_REFRESH")
	}
	r.Version++
	r.Enabled = req.Enabled
	if !r.Enabled {
		return r, nil
	}
	r.Label = strings.TrimSpace(req.Label)
	if !labelPattern.MatchString(r.Label) || req.LimitBytes <= 0 || req.LimitBytes > 1<<53-1 || req.ServerID <= 0 || len(req.NodeIDs) == 0 {
		return r, invalid("INVALID_BACKUP_RULE")
	}
	if r.ServerID > 0 && r.ServerID != req.ServerID && !slices.Contains(r.RetiredIDs, r.ServerID) {
		r.RetiredIDs = append(r.RetiredIDs, r.ServerID)
	}
	r.RetiredIDs = slices.DeleteFunc(r.RetiredIDs, func(id int64) bool { return id == req.ServerID })
	if r.RetiredIDs == nil {
		r.RetiredIDs = []int64{}
	}
	r.ServerID = req.ServerID
	r.NodeIDs = slices.Clone(req.NodeIDs)
	slices.Sort(r.NodeIDs)
	r.NodeIDs = slices.Compact(r.NodeIDs)
	r.LimitBytes = req.LimitBytes
	return r, nil
}

// SaveRule runs after the plan write in the same transaction, with the plan row locked.
func SaveRule(db *gorm.DB, p *subscribe.Subscribe, req *dto.BackupRule) error {
	rules, err := Rules(db.Clauses(clause.Locking{Strength: "UPDATE"}), p.Id)
	if err != nil {
		return err
	}
	r, err := nextRule(rules[p.Id], req)
	if err != nil {
		return err
	}
	if r.ServerID == 0 {
		return nil
	}
	r.PlanID = p.Id
	if r.Enabled || req == nil {
		var nodes []*node.Node
		if err := db.Preload("Server").Where("server_id IN ?", append(slices.Clone(r.RetiredIDs), r.ServerID)).Find(&nodes).Error; err != nil {
			return err
		}
		count := 0
		for _, n := range nodes {
			if Regular(p, n) {
				return invalid(fmt.Sprintf("BACKUP_NODE_CONFLICT: %s (#%d)", n.Name, n.Id))
			}
			if r.Matches(n) {
				count++
			}
		}
		if req != nil && r.Enabled && count != len(r.NodeIDs) {
			return invalid("BACKUP_NODE_UNAVAILABLE")
		}
	}
	if req == nil {
		return nil
	}
	return db.Save(&r).Error
}

func ValidateNode(db *gorm.DB, n *node.Node) error {
	rules, err := Rules(db)
	if err != nil {
		return err
	}
	for _, r := range rules {
		if slices.Contains(r.NodeIDs, n.Id) && r.Enabled && n.ServerId != r.ServerID {
			return invalid("BACKUP_NODE_IN_USE")
		}
		if !r.Reserved(n.ServerId) {
			continue
		}
		var plan subscribe.Subscribe
		if err := db.First(&plan, r.PlanID).Error; err != nil {
			return err
		}
		if Regular(&plan, n) {
			return invalid(fmt.Sprintf("BACKUP_NODE_CONFLICT: %s (#%d)", plan.Name, plan.Id))
		}
	}
	return nil
}
