package bouncer

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/klppl/nubbe/database"
)

// blockingStoreUserDB blocks StoreUser until release is closed.
type blockingStoreUserDB struct {
	database.Database
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (db *blockingStoreUserDB) StoreUser(ctx context.Context, u *database.User) error {
	db.once.Do(func() { close(db.entered) })
	<-db.release
	return db.Database.StoreUser(ctx, u)
}

func TestCreateUserDoesNotHoldLockAcrossDBWrite(t *testing.T) {
	db := &blockingStoreUserDB{
		Database: createTempSqliteDB(t),
		entered:  make(chan struct{}),
		release:  make(chan struct{}),
	}
	srv := NewServer(db)
	srv.Logger = newDebugLogger(t)
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	defer srv.Shutdown()

	const n = 8
	var created atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := srv.createUser(context.Background(), database.NewUser("alice")); err == nil {
				created.Add(1)
			}
		}()
	}

	<-db.entered
	// The server lock is free while the user is being stored.
	done := make(chan struct{})
	go func() {
		srv.getUser("someone")
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("server lock held across the DB write")
	}

	close(db.release)
	wg.Wait()
	if got := created.Load(); got != 1 {
		t.Fatalf("%d concurrent createUser calls succeeded, want 1", got)
	}
	if srv.getUser("alice") == nil {
		t.Fatal("created user is not running")
	}
}
