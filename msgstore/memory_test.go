package msgstore

import (
	"context"
	"testing"
	"time"

	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/database"
)

func TestMemoryMessageStoreEventsFilter(t *testing.T) {
	ctx := context.Background()
	ms := NewMemoryStore()
	net := &database.Network{ID: 1, Name: "libera"}

	startID, err := ms.LastMsgID(ctx, net, "#go", time.Now())
	if err != nil {
		t.Fatalf("LastMsgID: %v", err)
	}

	msgs := []*irc.Message{
		irc.MustParseMessage(":bob!b@h JOIN #go"),
		irc.MustParseMessage(":bob!b@h PRIVMSG #go :hello"),
		irc.MustParseMessage(":bob!b@h TOPIC #go :welcome"),
		irc.MustParseMessage(":bob!b@h PART #go :bye"),
		irc.MustParseMessage(":carol!c@h NOTICE #go :heads up"),
	}
	for _, m := range msgs {
		if _, err := ms.Append(ctx, net, "#go", m); err != nil {
			t.Fatalf("Append(%s): %v", m.Command, err)
		}
	}

	// Events=false returns only PRIVMSG and NOTICE.
	gotNoEvents, err := ms.LoadLatestID(ctx, startID, &LoadMessageOptions{
		Network: net,
		Entity:  "#go",
		Limit:   10,
		Events:  false,
	})
	if err != nil {
		t.Fatalf("LoadLatestID(events=false): %v", err)
	}
	if len(gotNoEvents) != 2 || gotNoEvents[0].Command != "PRIVMSG" || gotNoEvents[1].Command != "NOTICE" {
		t.Fatalf("events=false got %v, want [PRIVMSG, NOTICE]", gotNoEvents)
	}

	// Events=true returns all 5 messages in chronological order.
	gotEvents, err := ms.LoadLatestID(ctx, startID, &LoadMessageOptions{
		Network: net,
		Entity:  "#go",
		Limit:   10,
		Events:  true,
	})
	if err != nil {
		t.Fatalf("LoadLatestID(events=true): %v", err)
	}
	if len(gotEvents) != 5 || gotEvents[0].Command != "JOIN" || gotEvents[2].Command != "TOPIC" || gotEvents[4].Command != "NOTICE" {
		t.Fatalf("events=true got %v, want 5 messages", gotEvents)
	}

	// Limit takes the latest N matching messages.
	gotLimited, err := ms.LoadLatestID(ctx, startID, &LoadMessageOptions{
		Network: net,
		Entity:  "#go",
		Limit:   2,
		Events:  true,
	})
	if err != nil {
		t.Fatalf("LoadLatestID(limit=2): %v", err)
	}
	if len(gotLimited) != 2 || gotLimited[0].Command != "PART" || gotLimited[1].Command != "NOTICE" {
		t.Fatalf("limit=2 got %v, want [PART, NOTICE]", gotLimited)
	}
}
