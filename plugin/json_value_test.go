package plugin_test

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/klppl/nubbe/plugin"
	"github.com/klppl/nubbe/plugin/plugintest"
)

func TestJSONValueUpdate(t *testing.T) {
	ctx := context.Background()
	env := plugintest.New(t, func() plugin.Plugin { return &settingsPlugin{} }, nil)
	type data struct {
		Count int `json:"count"`
	}
	const key = plugin.JSONValue[data]("counter")
	const user = "alice"
	store := env.Host.Store()
	if got, ok, err := key.Load(store, user, ""); got.Count != 0 || ok || err != nil {
		t.Fatalf("missing value = %+v, %t, %v", got, ok, err)
	}
	if err := store.Set(ctx, user, "", string(key), `{"count":5}`); err != nil {
		t.Fatal(err)
	}
	const workers, edits = 8, 20
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range edits {
				err := key.Update(ctx, env.Host.Store(), user, "", func(d *data) error {
					d.Count++
					return nil
				})
				if err != nil {
					t.Errorf("update failed: %v", err)
					return
				}
			}
		}()
	}
	wg.Wait()
	want := 5 + workers*edits
	if got, ok, err := key.Load(store, user, ""); got.Count != want || !ok || err != nil {
		t.Fatalf("updated value = %+v, %t, %v", got, ok, err)
	}
	stop := errors.New("stop")
	if err := key.Update(ctx, store, user, "", func(d *data) error {
		d.Count++
		return stop
	}); !errors.Is(err, stop) {
		t.Fatalf("update error = %v", err)
	}
	if got, _, _ := key.Load(store, user, ""); got.Count != want {
		t.Fatalf("aborted update persisted: %+v", got)
	}
	if err := key.Update(ctx, store, user, "", func(*data) error {
		return plugin.ErrDeleteJSONValue
	}); err != nil {
		t.Fatal(err)
	}
	if _, ok := store.Get(user, "", string(key)); ok {
		t.Fatal("key remains after deletion")
	}
}
