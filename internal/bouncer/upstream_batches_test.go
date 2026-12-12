package bouncer

import (
	"context"
	"fmt"
	"testing"

	"gopkg.in/irc.v4"
)

// TestUpstreamBatchesCapped checks that a server opening batches without
// closing them can't grow the batch map past maxUpstreamBatches, and that
// the oldest batches are the ones dropped.
func TestUpstreamBatchesCapped(t *testing.T) {
	db := createTempSqliteDB(t)
	record := createTestUser(t, db)
	_, upstream := createTestUpstream(t, db, record)
	defer upstream.Close()

	srv := NewServer(db)
	srv.Logger = newDebugLogger(t)
	if err := srv.Start(); err != nil {
		t.Fatalf("failed to start server: %v", err)
	}
	defer srv.Shutdown()

	uc := mustAccept(t, upstream)
	defer uc.Close()
	registerUpstreamConnCaps(t, uc, "batch")

	const extra = 10
	for i := 0; i < maxUpstreamBatches+extra; i++ {
		uc.WriteMessage(&irc.Message{
			Prefix:  testServerPrefix,
			Command: "BATCH",
			Params:  []string{fmt.Sprintf("+b%d", i), "example.org/test"},
		})
	}
	roundtrip(t, uc)

	u := srv.getUser(testUsername)
	names, err := callUser(context.Background(), u, func(ctx context.Context, u *user) (map[string]bool, error) {
		m := make(map[string]bool)
		for name := range u.networks[0].conn.batches {
			m[name] = true
		}
		return m, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(names) != maxUpstreamBatches {
		t.Fatalf("%d open batches, want %d", len(names), maxUpstreamBatches)
	}
	for i := 0; i < maxUpstreamBatches+extra; i++ {
		if want := i >= extra; names[fmt.Sprintf("b%d", i)] != want {
			t.Errorf("batch b%d open = %v, want %v", i, !want, want)
		}
	}
}
