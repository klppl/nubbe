package database

import (
	"testing"
	"time"

	"github.com/klppl/nubbe/adminapi"
)

func TestPruneAuditHonorsCutoff(t *testing.T) {
	db, err := OpenTempSqliteDB()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := t.Context()
	cutoff := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	for i, when := range []time.Time{cutoff.Add(-time.Second), cutoff, cutoff.Add(time.Second)} {
		entry := adminapi.AuditEntry{Time: when, Surface: "unix", Actor: "uid:501", Action: "test", Outcome: "success"}
		if err := db.AppendAudit(ctx, entry); err != nil {
			t.Fatalf("inserting entry %d: %v", i, err)
		}
	}
	if err := db.PruneAudit(ctx, cutoff); err != nil {
		t.Fatal(err)
	}
	entries, err := db.ListAudit(ctx, 10, cutoff.Add(-time.Hour))
	if err != nil || len(entries) != 2 || !entries[0].Time.Equal(cutoff.Add(time.Second)) || !entries[1].Time.Equal(cutoff) {
		t.Fatalf("entries after retention = %+v, %v", entries, err)
	}
}
