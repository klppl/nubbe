package msgstore

import (
	"context"
	"errors"
	"testing"
	"time"

	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/database"
	"github.com/klppl/nubbe/xirc"
)

func TestFSFindMsgID(t *testing.T) {
	ctx := context.Background()
	user := &database.User{Username: "alice"}
	network := &database.Network{ID: 1, Name: "net", HistoryID: "h1"}
	ms := NewFSStore(t.TempDir(), user)
	defer ms.Close()

	base := time.Now().Add(-time.Hour).Truncate(time.Second)
	var ids []string
	for i, text := range []string{"one", "two", "three"} {
		id, err := ms.Append(ctx, network, "#c", &irc.Message{
			Tags:    irc.Tags{"time": xirc.FormatServerTime(base.Add(time.Duration(i) * time.Second))},
			Prefix:  &irc.Prefix{Name: "bob", User: "bob", Host: "host"},
			Command: "PRIVMSG",
			Params:  []string{"#c", text},
		})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}

	// History lines carry the ID Append returned.
	l, err := ms.LoadBeforeTime(ctx, time.Now(), time.Time{}, &LoadMessageOptions{Network: network, Entity: "#c", Limit: 10})
	if err != nil || len(l) != 3 {
		t.Fatalf("LoadBeforeTime() = %v, %v", l, err)
	}
	for i, msg := range l {
		if msg.Tags["msgid"] != ids[i] {
			t.Errorf("line %d msgid = %q, want %q", i, msg.Tags["msgid"], ids[i])
		}
		got, err := ms.FindMsgID(ctx, network, "#c", ids[i])
		if err != nil || got.Params[1] != msg.Params[1] {
			t.Errorf("FindMsgID(%d) = %v, %v", i, got, err)
		}
	}

	// IDs follow the network's history directory, not its name.
	renamed := *network
	renamed.Name = "renamed"
	if got, err := ms.FindMsgID(ctx, &renamed, "#c", ids[1]); err != nil || got.Params[1] != "two" {
		t.Errorf("FindMsgID after rename = %v, %v", got, err)
	}

	bad := formatFSMsgID(network.ID, "#c", base, 3) // not a line start
	if _, err := ms.FindMsgID(ctx, network, "#c", bad); !errors.Is(err, ErrUnknownMsgID) {
		t.Errorf("FindMsgID(mid-line) err = %v", err)
	}
	if _, err := ms.FindMsgID(ctx, network, "#other", ids[0]); !errors.Is(err, ErrUnknownMsgID) {
		t.Errorf("FindMsgID(other target) err = %v", err)
	}
	if _, err := ms.FindMsgID(ctx, network, "#c", "upstream-id"); !errors.Is(err, ErrUnknownMsgID) {
		t.Errorf("FindMsgID(upstream id) err = %v", err)
	}
}
