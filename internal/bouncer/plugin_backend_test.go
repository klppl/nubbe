package bouncer

import (
	"context"
	"sync"
	"testing"

	"github.com/klppl/nubbe/database"
	"github.com/klppl/nubbe/plugin"
)

type hookPluginDataDB struct {
	database.Database
	onStore func(ctx context.Context, userID int64, row *database.PluginData) error
}

func (h *hookPluginDataDB) StorePluginData(ctx context.Context, userID int64, row *database.PluginData) error {
	if h.onStore != nil {
		return h.onStore(ctx, userID, row)
	}
	return h.Database.StorePluginData(ctx, userID, row)
}

func TestPluginDataCacheWriteInvalidateRace(t *testing.T) {
	baseDB := createTempSqliteDB(t)
	createTestUser(t, baseDB)

	entered := make(chan struct{})
	proceed := make(chan struct{})
	var once sync.Once
	wrapped := &hookPluginDataDB{
		Database: baseDB,
		onStore: func(ctx context.Context, userID int64, row *database.PluginData) error {
			once.Do(func() {
				close(entered)
				<-proceed
			})
			return baseDB.StorePluginData(ctx, userID, row)
		},
	}

	cache := newPluginDataCache(wrapped)
	// Warm the initial cache entry (d1).
	if _, ok := cache.get("watch", plugin.KindData, testUsername, "", "k"); ok {
		t.Fatal("expected empty initial cache")
	}

	writeDone := make(chan error, 1)
	go func() {
		writeDone <- cache.set(context.Background(), "watch", plugin.KindData, testUsername, "", "k", "fresh")
	}()

	// Wait until set() has resolved d1 and entered StorePluginData, then
	// invalidate and reload a new cache entry (d2) before the DB write commits.
	<-entered
	cache.invalidate(testUsername)
	if _, ok := cache.get("watch", plugin.KindData, testUsername, "", "k"); ok {
		t.Fatal("unexpected value before DB write completed")
	}

	// Let StorePluginData complete and verify the active cache entry reflects it.
	close(proceed)
	if err := <-writeDone; err != nil {
		t.Fatalf("set failed: %v", err)
	}
	got, ok := cache.get("watch", plugin.KindData, testUsername, "", "k")
	if !ok || got != "fresh" {
		t.Fatalf("cache.get after concurrent invalidate+load = (%q, %v), want (%q, true)", got, ok, "fresh")
	}
}

func TestPluginDataCacheConcurrentWritesConsistent(t *testing.T) {
	baseDB := createTempSqliteDB(t)
	user := createTestUser(t, baseDB)
	cache := newPluginDataCache(baseDB)

	const workers = 8
	const iters = 25
	var wg sync.WaitGroup
	for w := range workers {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := range iters {
				val := string(rune('a'+id)) + string(rune('0'+(i%10)))
				if err := cache.set(context.Background(), "watch", plugin.KindData, testUsername, "", "shared", val); err != nil {
					t.Errorf("set failed: %v", err)
					return
				}
				if i%5 == 0 {
					cache.invalidate(testUsername)
				}
			}
		}(w)
	}
	wg.Wait()

	cached, ok := cache.get("watch", plugin.KindData, testUsername, "", "shared")
	if !ok {
		t.Fatal("expected cached value after concurrent writes")
	}
	rows, err := baseDB.ListPluginData(context.Background(), user.ID)
	if err != nil {
		t.Fatalf("ListPluginData: %v", err)
	}
	var dbVal string
	for _, r := range rows {
		if r.Plugin == "watch" && r.Kind == plugin.KindData && r.Key == "shared" {
			dbVal = r.Value
		}
	}
	if cached != dbVal {
		t.Fatalf("cache/DB divergence: cache=%q db=%q", cached, dbVal)
	}
}
