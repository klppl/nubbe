package main

import (
	"context"
	"fmt"
	"testing"

	"gopkg.in/irc.v4"
)

type fakeMessageStore struct {
	calls []struct {
		networkID int64
		target    string
		texts     []string
	}
}

func (f *fakeMessageStore) StoreMessages(_ context.Context, networkID int64, name string, msgs []*irc.Message) ([]int64, error) {
	texts := make([]string, len(msgs))
	ids := make([]int64, len(msgs))
	for i, m := range msgs {
		texts[i] = m.Params[1]
		ids[i] = int64(i + 1)
	}
	f.calls = append(f.calls, struct {
		networkID int64
		target    string
		texts     []string
	}{networkID: networkID, target: name, texts: texts})
	return ids, nil
}

func TestMessageBatcher(t *testing.T) {
	store := &fakeMessageStore{}
	b := newMessageBatcher(store, 3, 5)
	ctx := context.Background()

	mk := func(target, text string) *irc.Message {
		return &irc.Message{Command: "PRIVMSG", Params: []string{target, text}}
	}

	// Interleave two targets; #a hits batchSize=3 first.
	inputs := []struct {
		net    int64
		target string
		text   string
	}{
		{1, "#a", "a1"},
		{1, "#b", "b1"},
		{1, "#a", "a2"},
		{1, "#a", "a3"}, // flushes #a (3 msgs)
		{1, "#b", "b2"},
		{2, "#a", "n2-a1"},
	}
	for _, in := range inputs {
		if err := b.Add(ctx, in.net, in.target, mk(in.target, in.text)); err != nil {
			t.Fatal(err)
		}
	}
	if len(store.calls) != 1 || store.calls[0].target != "#a" || len(store.calls[0].texts) != 3 {
		t.Fatalf("after batch threshold: calls = %+v", store.calls)
	}
	if err := b.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	if len(store.calls) != 3 {
		t.Fatalf("after flush: len(calls) = %d, want 3 (%+v)", len(store.calls), store.calls)
	}
	if fmt.Sprint(store.calls[1].texts) != "[b1 b2]" || fmt.Sprint(store.calls[2].texts) != "[n2-a1]" {
		t.Fatalf("unexpected flushed batches: %+v", store.calls)
	}
}
