package trafficagg

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/perfect-panel/server/internal/backup"
	trafficEntity "github.com/perfect-panel/server/internal/model/entity/traffic"
	"github.com/perfect-panel/server/internal/model/entity/user"
	"github.com/perfect-panel/server/internal/repository"
	"github.com/perfect-panel/server/pkg/logger"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type ledger struct {
	Backup bool
	Cycle  int64
}

func (l ledger) field(serverID, sid int64, kind string) string {
	if l.Cycle == 0 {
		return trafficField(serverID, sid, kind)
	}
	book := "m"
	if l.Backup {
		book = "b"
	}
	return fmt.Sprintf("v2|%d|%d|%s|%d|%s", serverID, sid, book, l.Cycle, kind)
}

func (l ledger) charge(item UserTraffic, ratio, multiplier float32) (int64, int64, error) {
	if item.Download < 0 || item.Upload < 0 || item.Download > math.MaxInt64-item.Upload {
		return 0, 0, errors.New("invalid traffic amount")
	}
	if l.Backup {
		return item.Download, item.Upload, nil
	}
	d, u := int64(float32(item.Download)*ratio*multiplier), int64(float32(item.Upload)*ratio*multiplier)
	if d < 0 || u < 0 || d > math.MaxInt64-u {
		return 0, 0, errors.New("weighted traffic overflow")
	}
	return d, u, nil
}

type reportLedger struct {
	SID        int64   `gorm:"column:sid"`
	ServerID   int64   `gorm:"column:server_id"`
	RetiredIDs []int64 `gorm:"serializer:json"`
	CycleNo    int64
}

// One read at receipt, not at flush: a plan change or reset must not reclassify
// traffic that was already received. Do not cache a cycle across requests.
func ledgers(db *gorm.DB, serverID int64, logs []UserTraffic) (map[int64]ledger, error) {
	ids := make([]int64, 0, len(logs))
	for _, item := range logs {
		if item.SID > 0 {
			ids = append(ids, item.SID)
		}
	}
	var rows []reportLedger
	err := db.Table("user_subscribe AS s").
		Select("s.id AS sid, COALESCE(r.server_id, 0) AS server_id, r.retired_ids, COALESCE(u.cycle_no, 1) AS cycle_no").
		Joins("LEFT JOIN subscribe_backup_rule AS r ON r.plan_id = s.subscribe_id").
		Joins("LEFT JOIN user_subscribe_backup AS u ON u.user_subscribe_id = s.id").
		// Keep the cycle on main reports after moving to a plan without a rule.
		Where("s.id IN ? AND (r.plan_id IS NOT NULL OR u.user_subscribe_id IS NOT NULL)", ids).Find(&rows).Error
	if err != nil {
		return nil, err
	}
	result := make(map[int64]ledger, len(rows))
	for _, row := range rows {
		if row.SID <= 0 || row.ServerID < 0 || row.CycleNo < 1 {
			return nil, errors.New("invalid backup ledger mapping")
		}
		r := backup.Rule{ServerID: row.ServerID, RetiredIDs: row.RetiredIDs}
		result[row.SID] = ledger{Backup: r.Reserved(serverID), Cycle: row.CycleNo}
	}
	return result, nil
}

// Never write a new aggregate under an already frozen minute. Both directions
// and the index change atomically with respect to the processing rename.
var appendReport = redis.NewScript(`
if redis.call("EXISTS",KEYS[2],KEYS[3],KEYS[4])>0 then return 0 end
for i=4,#ARGV,2 do redis.call("HINCRBY",KEYS[1],ARGV[i],ARGV[i+1]) end
redis.call("EXPIRE",KEYS[1],ARGV[1])
redis.call("ZADD",KEYS[5],ARGV[2],ARGV[3])
return 1`)

func writeReport(ctx context.Context, client *redis.Client, minute time.Time, fields []any) error {
	if len(fields) == 0 {
		return nil
	}
	for i := 0; i < 3; i++ {
		suffix := minute.Format(bucketLayout)
		keys := []string{bucketPrefix + suffix, processingBucketPrefix + suffix, processedBucketPrefix + suffix, deadLetterBucketKey(suffix), bucketIndexKey}
		args := append([]any{int64(bucketTTL / time.Second), minute.Unix(), suffix}, fields...)
		ok, err := appendReport.Run(ctx, client, keys, args...).Int()
		if err != nil {
			return err
		}
		if ok == 1 {
			return nil
		}
		minute = minute.Add(time.Minute)
	}
	return errors.New("traffic report minute already frozen")
}

const batchField = "_batch_id"

var identifyBatch = redis.NewScript(`
if redis.call("EXISTS",KEYS[1])==0 then return {} end
redis.call("HSETNX",KEYS[1],ARGV[1],ARGV[2])
return redis.call("HGETALL",KEYS[1])`)

func readBatch(ctx context.Context, client *redis.Client, key string) (string, map[string]string, error) {
	values, err := identifyBatch.Run(ctx, client, []string{key}, batchField, uuid.NewString()).StringSlice()
	if err != nil {
		return "", nil, err
	}
	m := make(map[string]string, len(values)/2)
	for i := 0; i+1 < len(values); i += 2 {
		m[values[i]] = values[i+1]
	}
	id := m[batchField]
	delete(m, batchField)
	return id, m, nil
}

type receipt struct {
	BatchID string `gorm:"primaryKey"`
}

func (receipt) TableName() string { return "traffic_flush_receipt" }

func splitDeltas(ctx context.Context, subs []*user.Subscribe, usage map[int64]backup.Usage, deltas []trafficDelta, at time.Time) ([]trafficEntity.SubscribeTrafficDelta, map[int64]backup.Usage, []*trafficEntity.TrafficLog, error) {
	byID := make(map[int64]*user.Subscribe, len(subs))
	for _, s := range subs {
		byID[s.Id] = s
	}
	var updates []trafficEntity.SubscribeTrafficDelta
	changed := make(map[int64]backup.Usage)
	var logs []*trafficEntity.TrafficLog
	for _, d := range deltas {
		s := byID[d.SubscribeId]
		if s == nil {
			logger.WithContext(ctx).Error("[TrafficAggregator] subscription missing", logger.Field("sid", d.SubscribeId))
			continue
		}
		entry := &trafficEntity.TrafficLog{ServerId: d.ServerId, SubscribeId: s.Id, UserId: s.UserId, Download: d.Download, Upload: d.Upload, Timestamp: at, IsBackup: d.Backup}
		logs = append(logs, entry)
		u, ok := usage[s.Id]
		if !ok {
			u = backup.Usage{UserSubscribeID: s.Id, CycleNo: 1}
		}
		if d.Cycle > 0 {
			entry.CycleNo = &d.Cycle
		}
		// Legacy fields predate opt-in; a first reset supersedes their main debit too.
		if max(d.Cycle, 1) < u.CycleNo {
			continue
		}
		if d.Cycle > u.CycleNo {
			return nil, nil, nil, fmt.Errorf("future traffic cycle for subscription %d", s.Id)
		}
		if d.Backup {
			if d.Download > math.MaxInt64-u.Download || d.Upload > math.MaxInt64-u.Upload {
				return nil, nil, nil, errors.New("backup traffic overflow")
			}
			u.Download += d.Download
			u.Upload += d.Upload
			usage[s.Id] = u
			changed[s.Id] = u
		} else {
			if d.Download > math.MaxInt64-s.Download || d.Upload > math.MaxInt64-s.Upload {
				return nil, nil, nil, errors.New("main traffic overflow")
			}
			s.Download += d.Download
			s.Upload += d.Upload
			updates = append(updates, trafficEntity.SubscribeTrafficDelta{SubscribeId: s.Id, Download: d.Download, Upload: d.Upload})
		}
	}
	return updates, changed, logs, nil
}

func (a *Aggregator) persistBucket(ctx context.Context, suffix, batchID string, deltas []trafficDelta) error {
	at, err := parseBucketTime(suffix)
	if err != nil {
		return err
	}
	if _, err := uuid.Parse(batchID); err != nil {
		return errors.New("invalid traffic batch identifier")
	}
	ids := make([]int64, 0, len(deltas))
	for _, d := range deltas {
		ids = append(ids, d.SubscribeId)
	}
	return a.svc.Store.InTx(ctx, func(store repository.Store) error {
		db := store.DB().WithContext(ctx)
		claim := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&receipt{BatchID: batchID})
		if claim.Error != nil || claim.RowsAffected == 0 {
			return claim.Error
		}
		subs, err := backup.Lock(db, ids)
		if err != nil {
			return err
		}
		usage, err := backup.Usages(db.Clauses(clause.Locking{Strength: "UPDATE"}), ids)
		if err != nil {
			return err
		}
		updates, changed, logs, err := splitDeltas(ctx, subs, usage, deltas, at)
		if err != nil {
			return err
		}
		if err := store.UserSubscription().BatchUpdateUserSubscribeWithTraffic(ctx, updates); err != nil {
			return err
		}
		for _, s := range subs {
			if u, ok := changed[s.Id]; ok {
				if err := db.Save(&u).Error; err != nil {
					return err
				}
			}
		}
		if len(logs) == 0 {
			return nil
		}
		return store.TrafficLog().InsertBatch(ctx, logs, defaultTrafficBatchSize)
	})
}

func parseLedger(parts []string) (ledger, []string, error) {
	if len(parts) == 3 {
		return ledger{}, parts, nil
	}
	if len(parts) != 6 || parts[0] != "v2" || (parts[3] != "m" && parts[3] != "b") {
		return ledger{}, nil, errors.New("bad ledger field")
	}
	cycle, err := strconv.ParseInt(parts[4], 10, 64)
	if err != nil || cycle < 1 {
		return ledger{}, nil, errors.New("bad cycle")
	}
	return ledger{Backup: parts[3] == "b", Cycle: cycle}, []string{parts[1], parts[2], parts[5]}, nil
}
