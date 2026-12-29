package server

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/perfect-panel/server/internal/backup"
	"github.com/perfect-panel/server/internal/model/dto"
	"github.com/perfect-panel/server/internal/model/entity/node"
	"github.com/perfect-panel/server/internal/model/entity/subscribe"
	"github.com/perfect-panel/server/internal/model/entity/user"
	"github.com/perfect-panel/server/internal/svc"
	"github.com/perfect-panel/server/pkg/logger"
	"github.com/perfect-panel/server/pkg/timeutil"
	"github.com/perfect-panel/server/pkg/tool"
	"github.com/perfect-panel/server/pkg/uuidx"
	"github.com/perfect-panel/server/pkg/xerr"
)

type GetServerUserListLogic struct {
	logger.Logger
	ctx      context.Context
	svcCtx   *svc.ServiceContext
	request  RequestMeta
	response ResponseMeta
}

// NewGetServerUserListLogic Get user list
func NewGetServerUserListLogic(ctx context.Context, svcCtx *svc.ServiceContext, request RequestMeta) *GetServerUserListLogic {
	return &GetServerUserListLogic{
		Logger:   logger.WithContext(ctx),
		ctx:      ctx,
		svcCtx:   svcCtx,
		request:  request,
		response: NewResponseMeta(),
	}
}

func (l *GetServerUserListLogic) ResponseMeta() ResponseMeta {
	return l.response
}

func placeholderServerUser(serverID int64, protocol, secret string) dto.ServerUser {
	name := fmt.Sprintf("ppanel:server-user-placeholder:%d:%s:%s", serverID, strings.TrimSpace(protocol), secret)
	return dto.ServerUser{
		Id:   1,
		UUID: uuidx.NewDeterministicUUID(name).String(),
	}
}

func mergeSubscribeLists(lists ...[]*subscribe.Subscribe) []*subscribe.Subscribe {
	seen := make(map[int64]struct{})
	result := make([]*subscribe.Subscribe, 0)
	for _, list := range lists {
		for _, item := range list {
			if item == nil {
				continue
			}
			if _, ok := seen[item.Id]; ok {
				continue
			}
			seen[item.Id] = struct{}{}
			result = append(result, item)
		}
	}
	return result
}

func (l *GetServerUserListLogic) queryMatchedSubscribes(nodeIds []int64, nodeTags []string) ([]*subscribe.Subscribe, error) {
	var lists [][]*subscribe.Subscribe
	if len(nodeIds) > 0 {
		_, subs, err := l.svcCtx.Store.Subscribe().FilterList(l.ctx, &subscribe.FilterParams{
			Page: 1,
			Size: 9999,
			Node: nodeIds,
		})
		if err != nil {
			return nil, err
		}
		lists = append(lists, subs)
	}

	nodeTags = tool.RemoveDuplicateElements(nodeTags...)
	if len(nodeTags) > 0 {
		_, subs, err := l.svcCtx.Store.Subscribe().FilterList(l.ctx, &subscribe.FilterParams{
			Page: 1,
			Size: 9999,
			Tags: nodeTags,
		})
		if err != nil {
			return nil, err
		}
		lists = append(lists, subs)
	}

	return mergeSubscribeLists(lists...), nil
}

func (l *GetServerUserListLogic) cachedUserList(cacheKey string) (*dto.GetServerUserListResponse, error) {
	cache, _ := l.svcCtx.Redis.Get(l.ctx, cacheKey).Result()
	if cache == "" {
		return nil, nil
	}
	etag := tool.GenerateETag([]byte(cache))
	if l.request.IfNoneMatch == etag {
		return nil, xerr.StatusNotModified
	}
	l.response.SetHeader("ETag", etag)
	resp := &dto.GetServerUserListResponse{}
	if err := json.Unmarshal([]byte(cache), resp); err != nil {
		l.Errorw("[ServerUserListCacheKey] json unmarshal error", logger.Field("error", err.Error()))
		return nil, err
	}
	return resp, nil
}

func (l *GetServerUserListLogic) GetServerUserList(req *dto.GetServerUserListRequest) (resp *dto.GetServerUserListResponse, err error) {
	cacheKey := fmt.Sprintf("%s%d:%s", node.ServerUserListCacheKey, req.ServerId, req.Protocol)
	db := l.svcCtx.Store.DB().WithContext(l.ctx)
	rules, err := backup.Rules(db)
	if err != nil {
		return nil, err
	}
	if len(rules) == 0 {
		if cached, err := l.cachedUserList(cacheKey); cached != nil || err != nil {
			return cached, err
		}
	}
	generation, err := l.svcCtx.Store.Node().ServerCacheGeneration(l.ctx, req.ServerId)
	if err != nil {
		return nil, err
	}
	server, err := l.svcCtx.Store.Node().FindOneServer(l.ctx, req.ServerId)
	if err != nil {
		return nil, err
	}

	_, nodes, err := l.svcCtx.Store.Node().FilterNodeList(l.ctx, &node.FilterNodeParams{
		Page:     1,
		Size:     1000,
		ServerId: []int64{server.Id},
		Protocol: req.Protocol,
		Preload:  len(rules) > 0,
	})
	if err != nil {
		l.Errorw("FilterNodeList error", logger.Field("error", err.Error()))
		return nil, err
	}
	var nodeTag []string
	var nodeIds []int64
	for _, n := range nodes {
		nodeIds = append(nodeIds, n.Id)
		if n.Tags != "" {
			nodeTag = append(nodeTag, strings.Split(n.Tags, ",")...)
		}
	}

	subs, err := l.queryMatchedSubscribes(nodeIds, nodeTag)
	if err != nil {
		l.Errorw("QuerySubscribeIdsByServerIdAndServerGroupId error", logger.Field("error", err.Error()))
		return nil, err
	}
	// Only affected server/protocol pairs require a fresh balance and expiry
	// check on every poll. Other lists retain their existing Redis cache.
	for _, rule := range rules {
		if rule.Reserved(req.ServerId) {
			cacheKey = ""
			break
		}
	}
	for _, plan := range subs {
		if _, ok := rules[plan.Id]; ok {
			cacheKey = ""
			break
		}
	}
	if cacheKey != "" && len(rules) > 0 {
		if cached, err := l.cachedUserList(cacheKey); cached != nil || err != nil {
			return cached, err
		}
	}
	// Never authorize a reserved server via a normal tag, even after disabling
	// or moving the backup rule. Only a selected, enabled protocol may grant it.
	var extra []int64
	for id, r := range rules {
		for _, n := range nodes {
			if r.Matches(n) {
				extra = append(extra, id)
				break
			}
		}
	}
	var plans []*subscribe.Subscribe
	if len(extra) > 0 {
		if err := db.Where("id IN ?", extra).Order("id").Find(&plans).Error; err != nil {
			return nil, err
		}
	}
	normal := subs[:0]
	for _, p := range subs {
		r, hasRule := rules[p.Id]
		if r.Reserved(req.ServerId) {
			continue
		}
		if hasRule {
			matched := false
			for _, n := range nodes {
				if n.Enabled != nil && *n.Enabled && backup.Regular(p, n) && backup.Supports(n.Server, n.Protocol) {
					matched = true
					break
				}
			}
			if !matched {
				continue
			}
		}
		normal = append(normal, p)
	}
	subs = mergeSubscribeLists(normal, plans)
	users := make([]dto.ServerUser, 0)
	for _, sub := range subs {
		if err := l.svcCtx.Store.UserSubscription().ActivatePendingSubscribesBySubscribeId(l.ctx, sub.Id); err != nil {
			return nil, err
		}
		r, configured := rules[sub.Id]
		var data []*user.Subscribe
		var states map[int64]backup.State
		if configured {
			statuses := []int64{int64(user.SubscribeStatusActive)}
			if r.Reserved(req.ServerId) {
				statuses = append(statuses, int64(user.SubscribeStatusFinished))
			}
			if err := db.Where("subscribe_id = ? AND status IN ?", sub.Id, statuses).Order("id").Find(&data).Error; err != nil {
				return nil, err
			}
			states, err = backup.States(db, data, rules, timeutil.Now())
		} else {
			data, err = l.svcCtx.Store.UserSubscription().FindUsersSubscribeBySubscribeId(l.ctx, sub.Id)
		}
		if err != nil {
			return nil, err
		}
		for _, datum := range data {
			if configured {
				state := states[datum.Id]
				if r.Reserved(req.ServerId) && !state.BackupOK || !r.Reserved(req.ServerId) && !state.MainOK {
					continue
				}
			}
			users = append(users, dto.ServerUser{
				Id:          datum.Id,
				UUID:        datum.UUID,
				SpeedLimit:  sub.SpeedLimit,
				DeviceLimit: sub.DeviceLimit,
			})
		}
	}
	if len(users) == 0 {
		users = append(users, placeholderServerUser(req.ServerId, req.Protocol, l.svcCtx.Config.Node.NodeSecret))
	}
	resp = &dto.GetServerUserListResponse{
		Users: users,
	}
	return l.storeUserListResponse(req.ServerId, generation, cacheKey, resp)
}

func (l *GetServerUserListLogic) storeUserListResponse(serverID, generation int64, cacheKey string, resp *dto.GetServerUserListResponse) (*dto.GetServerUserListResponse, error) {
	val, _ := json.Marshal(resp)
	etag := tool.GenerateETag(val)
	l.response.SetHeader("ETag", etag)
	if cacheKey != "" {
		if err := l.svcCtx.Store.Node().SetServerCache(l.ctx, serverID, cacheKey, string(val), generation); err != nil {
			l.Errorw("[ServerUserListCacheKey] cache set error", logger.Field("error", err.Error()))
		}
	}
	//  Check If-None-Match header
	if match := l.request.IfNoneMatch; match == etag {
		return nil, xerr.StatusNotModified
	}
	return resp, nil
}
