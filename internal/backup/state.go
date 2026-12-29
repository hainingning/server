package backup

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/perfect-panel/server/internal/model/entity/node"
	"github.com/perfect-panel/server/internal/model/entity/user"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// A server (including all of its protocols) is one accounting boundary for a plan.
// Keep former servers reserved: a late report must never fall back to main traffic.
type Rule struct {
	PlanID     int64 `gorm:"primaryKey;autoIncrement:false"`
	Enabled    bool
	ServerID   int64
	NodeIDs    []int64 `gorm:"serializer:json"`
	RetiredIDs []int64 `gorm:"serializer:json"`
	Label      string
	LimitBytes int64
	Version    int64
}

func (Rule) TableName() string { return "subscribe_backup_rule" }
func (r Rule) Reserved(id int64) bool {
	return id > 0 && (id == r.ServerID || slices.Contains(r.RetiredIDs, id))
}

type Usage struct {
	UserSubscribeID int64 `gorm:"primaryKey;autoIncrement:false"`
	CycleNo         int64
	Upload          int64
	Download        int64
	ResetDay        string
}

func (Usage) TableName() string { return "user_subscribe_backup" }
func (u Usage) Used() int64 {
	if u.Upload < 0 || u.Download < 0 || u.Upload > math.MaxInt64-u.Download {
		return math.MaxInt64
	}
	return u.Upload + u.Download
}

type State struct {
	Rule             Rule
	Usage            Usage
	MainOK, BackupOK bool
}

func Expired(s *user.Subscribe, now time.Time) bool {
	return !s.ExpireTime.IsZero() && s.ExpireTime.Unix() != 0 && !s.ExpireTime.After(now)
}
func Exhausted(s *user.Subscribe) bool {
	return s.Traffic > 0 && (s.Upload >= s.Traffic || s.Download >= s.Traffic-s.Upload)
}
func Eligible(s *user.Subscribe, now time.Time) bool {
	return (s.Status == user.SubscribeStatusActive || s.Status == user.SubscribeStatusFinished) && !s.StartTime.After(now) && !Expired(s, now)
}

func Evaluate(s *user.Subscribe, r Rule, u Usage, enabled bool, now time.Time) State {
	valid := enabled && Eligible(s, now)
	return State{Rule: r, Usage: u,
		MainOK:   valid && s.Status == user.SubscribeStatusActive && !Exhausted(s),
		BackupOK: valid && r.Enabled && u.Used() < r.LimitBytes}
}

func (s State) Notice() string {
	if !s.Rule.Enabled || (!s.MainOK && !s.BackupOK) {
		return ""
	}
	if !s.BackupOK && s.Usage.Used() < s.Rule.LimitBytes {
		return "📢 说明勿选｜" + s.Rule.Label + " 备用线路暂不可用"
	}
	if !s.BackupOK {
		return "📢 说明勿选｜" + s.Rule.Label + " 本周期备用流量已用尽，随套餐重置"
	}
	amount := strings.TrimRight(strings.TrimRight(strconv.FormatFloat(float64(s.Rule.LimitBytes)/(1<<30), 'f', 4, 64), "0"), ".")
	if amount == "0" {
		amount = "<0.0001"
	}
	if !s.MainOK {
		return fmt.Sprintf("📢 说明勿选｜主流量已用尽，仍可用 %s 备用｜每周期 %s GB，随套餐重置", s.Rule.Label, amount)
	}
	return fmt.Sprintf("📢 说明勿选｜主线换 IP 后若超时，可切 %s 备用｜每周期 %s GB，随套餐重置，不扣主流量", s.Rule.Label, amount)
}

func Rules(db *gorm.DB, plans ...int64) (map[int64]Rule, error) {
	var rows []Rule
	if len(plans) > 0 {
		db = db.Where("plan_id IN ?", plans)
	}
	if err := db.Find(&rows).Error; err != nil {
		return nil, err
	}
	rules := make(map[int64]Rule, len(rows))
	for _, r := range rows {
		rules[r.PlanID] = r
	}
	return rules, nil
}

// Lock subscription rows in the same order on both reset and flush.
func Lock(db *gorm.DB, ids []int64) ([]*user.Subscribe, error) {
	var subs []*user.Subscribe
	err := db.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id IN ?", ids).Order("id").Find(&subs).Error
	return subs, err
}

func Usages(db *gorm.DB, ids []int64) (map[int64]Usage, error) {
	var rows []Usage
	if len(ids) > 0 {
		if err := db.Where("user_subscribe_id IN ?", ids).Find(&rows).Error; err != nil {
			return nil, err
		}
	}
	result := make(map[int64]Usage, len(rows))
	for _, u := range rows {
		result[u.UserSubscribeID] = u
	}
	return result, nil
}

func States(db *gorm.DB, subs []*user.Subscribe, rules map[int64]Rule, now time.Time) (map[int64]State, error) {
	states := make(map[int64]State)
	var ids, accounts []int64
	for _, s := range subs {
		if _, ok := rules[s.SubscribeId]; ok {
			ids = append(ids, s.Id)
			accounts = append(accounts, s.UserId)
		}
	}
	if len(ids) == 0 {
		return states, nil
	}
	usage, err := Usages(db, ids)
	if err != nil {
		return nil, err
	}
	var active []int64
	if err := db.Model(&user.User{}).Where("id IN ? AND enable = ?", accounts, true).Pluck("id", &active).Error; err != nil {
		return nil, err
	}
	enabled := make(map[int64]bool, len(active))
	for _, id := range active {
		enabled[id] = true
	}
	for _, s := range subs {
		if r, ok := rules[s.SubscribeId]; ok {
			states[s.Id] = Evaluate(s, r, usage[s.Id], enabled[s.UserId], now)
		}
	}
	return states, nil
}

func Supports(server *node.Server, protocol string) bool {
	if server == nil {
		return false
	}
	protocols, err := server.UnmarshalProtocols()
	if err != nil {
		return false
	}
	for _, p := range protocols {
		if p.Enable && strings.EqualFold(p.Type, protocol) {
			return true
		}
	}
	return false
}

func (r Rule) Matches(n *node.Node) bool {
	return r.Enabled && n.ServerId == r.ServerID && slices.Contains(r.NodeIDs, n.Id) && n.Enabled != nil && *n.Enabled && Supports(n.Server, n.Protocol)
}

// Read fresh subscription data for plans with a rule. Never re-authorize a rotated token.
func Resolve(db *gorm.DB, s *user.Subscribe, now time.Time) (*State, error) {
	rules, err := Rules(db, s.SubscribeId)
	if err != nil || len(rules) == 0 {
		return nil, err
	}
	var fresh user.Subscribe
	if err := db.Where("id = ? AND token = ? AND subscribe_id = ?", s.Id, s.Token, s.SubscribeId).First(&fresh).Error; err != nil {
		return nil, err
	}
	states, err := States(db, []*user.Subscribe{&fresh}, rules, now)
	if err != nil {
		return nil, err
	}
	*s = fresh
	state := states[s.Id]
	if state.BackupOK {
		available, err := availablePlans(db, rules)
		if err != nil {
			return nil, err
		}
		state.BackupOK = available[s.SubscribeId]
	}
	return &state, nil
}

func (s State) Nodes(db *gorm.DB, regular []*node.Node) ([]*node.Node, error) {
	var result []*node.Node
	if s.MainOK {
		for _, n := range regular {
			if !s.Rule.Reserved(n.ServerId) {
				result = append(result, n)
			}
		}
	}
	if s.BackupOK {
		var candidates []*node.Node
		if err := db.Preload("Server").Where("server_id = ? AND id IN ? AND enabled = ?", s.Rule.ServerID, s.Rule.NodeIDs, true).Order("sort, id").Find(&candidates).Error; err != nil {
			return nil, err
		}
		for _, n := range candidates {
			if s.Rule.Matches(n) {
				result = append(result, n)
			}
		}
	}
	return result, nil
}
