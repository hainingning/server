package trafficagg

import (
	"context"
	"math"
	"sync"
	"testing"
	"time"

	"github.com/perfect-panel/server/internal/backup"
	"github.com/perfect-panel/server/internal/model/entity/user"
	"gorm.io/gorm/schema"
)

func TestBackupChargeAndCycleBoundaries(t *testing.T) {
	ctx := context.Background()
	item := UserTraffic{SID: 31, Download: 1<<31 + 7, Upload: 4}
	book := ledger{Cycle: 3, Backup: true}
	d, u, err := book.charge(item, 3, 2)
	if err != nil || d != item.Download || u != 4 {
		t.Fatal("backup must be exact and unweighted", d, u, err)
	}
	if _, _, err := book.charge(UserTraffic{Download: math.MaxInt64, Upload: 1}, 1, 1); err == nil {
		t.Fatal("overflow")
	}
	item.Download = 10
	if d, u, err := (ledger{}).charge(item, 2, 3); err != nil || d != 60 || u != 24 {
		t.Fatal("normal multiplier lost")
	}
	fields := map[string]string{
		book.field(20, 31, "u"): "5", book.field(20, 31, "d"): "6",
		"v2|20|31|b|2|d": "500", "v2|10|31|m|2|d": "800",
		"v2|10|31|m|3|d": "7", "v2|20|32|b|1|u": "13",
		"10|33|d": "9",
	}
	subs := []*user.Subscribe{{Id: 31, UserId: 1}, {Id: 32, UserId: 1}, {Id: 33, UserId: 2}}
	usages := map[int64]backup.Usage{31: {UserSubscribeID: 31, CycleNo: 3, Download: 1}}
	main, extra, logs, err := splitDeltas(ctx, subs, usages, parseTrafficDeltas(ctx, fields), time.Now())
	if err != nil || len(logs) != 6 || len(main) != 2 || len(extra) != 2 {
		t.Fatal(err, logs, main, extra)
	}
	if extra[31].Used() != 12 || extra[32].Used() != 13 || subs[0].Download != 7 || subs[1].Upload != 0 || subs[2].Download != 9 {
		t.Fatal(main, extra)
	}
	for _, entry := range logs {
		if (entry.ServerId == 20) != entry.IsBackup {
			t.Fatalf("wrong ledger %+v", entry)
		}
	}
}

func TestFrozenReportRetainsBatchIDAndRejectsLateWrites(t *testing.T) {
	_, client := newTestAggregator(t)
	ctx := context.Background()
	minute := time.Now().Truncate(time.Minute)
	suffix := minute.Format(bucketLayout)
	fields := []any{"v2|20|31|b|1|u", 12, "v2|20|31|b|1|d", 13}
	if err := writeReport(ctx, client, minute, fields); err != nil {
		t.Fatal(err)
	}
	key := processingBucketPrefix + suffix
	if err := client.Rename(ctx, bucketPrefix+suffix, key).Err(); err != nil {
		t.Fatal(err)
	}
	id, values, err := readBatch(ctx, client, key)
	if err != nil || id == "" || len(values) != 2 {
		t.Fatal(id, values, err)
	}
	if err := writeReport(ctx, client, minute, fields); err != nil {
		t.Fatal(err)
	}
	again, _, err := readBatch(ctx, client, key)
	if err != nil || id != again {
		t.Fatal("retry changed batch id")
	}
	if client.Exists(ctx, bucketPrefix+suffix).Val() != 0 || client.Exists(ctx, bucketPrefix+minute.Add(time.Minute).Format(bucketLayout)).Val() != 1 {
		t.Fatal("late report lost")
	}
}

func TestReportLedgerColumnMapping(t *testing.T) {
	model, err := schema.Parse(&reportLedger{}, &sync.Map{}, schema.NamingStrategy{SingularTable: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, column := range []string{"sid", "server_id", "retired_ids", "cycle_no"} {
		if model.FieldsByDBName[column] == nil {
			t.Fatalf("report ledger cannot scan %q", column)
		}
	}
}
