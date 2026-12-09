package bouncer

import (
	"cmp"
	"context"
	"math"
	"slices"
	"strings"
	"time"

	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/msgstore"
	"github.com/klppl/nubbe/xirc"
)

// History browsing and search. BouncerServ "history", the web admin history
// page and the JSON API all go through these methods. They read the store on
// the user goroutine, like CHATHISTORY does.

// maxHistorySearchTargets bounds a search over every target of a network.
const maxHistorySearchTargets = 200

func historyStore(net *network) (msgstore.ChatHistoryStore, error) {
	store, ok := net.user.msgStore.(msgstore.ChatHistoryStore)
	if !ok || msgstore.IsMemoryStore(net.user.msgStore) {
		return nil, adminapi.ErrHistoryUnavailable
	}
	return store, nil
}

func (s *adminService) ListHistoryTargets(ctx context.Context, username string, networkID int64) ([]adminapi.HistoryTarget, error) {
	return withNetwork(ctx, s, username, networkID, func(ctx context.Context, net *network) ([]adminapi.HistoryTarget, error) {
		store, err := historyStore(net)
		if err != nil {
			return nil, err
		}
		targets, err := store.ListTargets(ctx, &net.Network, time.Now(), time.Unix(0, 0), maxHistorySearchTargets, false)
		if err != nil {
			return nil, err
		}
		out := make([]adminapi.HistoryTarget, 0, len(targets))
		for _, t := range targets {
			if t.Name == serviceNickCM {
				continue
			}
			out = append(out, adminapi.HistoryTarget{Name: t.Name, LatestMessage: t.LatestMessage})
		}
		// Newest first.
		slices.SortStableFunc(out, func(a, b adminapi.HistoryTarget) int { return b.LatestMessage.Compare(a.LatestMessage) })
		return out, nil
	})
}

func (s *adminService) QueryHistory(ctx context.Context, username string, networkID int64, q adminapi.HistoryQuery) (_ []adminapi.HistoryMessage, auditErr error) {
	if err := q.Normalize(); err != nil {
		return nil, err
	}
	if q.Export && q.Cursor == "" {
		defer func() {
			target := auditNetwork(username, networkID)
			if q.Target != "" {
				target += "/" + q.Target
			}
			s.recordAudit(ctx, "history.export", target, auditErr)
		}()
	}
	return withNetwork(ctx, s, username, networkID, func(ctx context.Context, net *network) ([]adminapi.HistoryMessage, error) {
		store, err := historyStore(net)
		if err != nil {
			return nil, err
		}
		pager, ok := store.(msgstore.HistoryPager)
		if !ok {
			return nil, adminapi.ErrHistoryUnavailable
		}
		if q.Target != "" {
			q.Target = net.casemap(q.Target)
		}
		targets := []string{q.Target}
		if q.Target == "" {
			l, err := store.ListTargets(ctx, &net.Network, time.Now(), time.Unix(0, 0), maxHistorySearchTargets, false)
			if err != nil {
				return nil, err
			}
			targets = targets[:0]
			for _, t := range l {
				if t.Name != serviceNickCM {
					targets = append(targets, t.Name)
				}
			}
		}
		return loadHistoryPage(ctx, net, pager, targets, q)
	})
}

// historyEntry is a paged message and the target it was stored under, which
// can differ from the message's first parameter for private messages.
type historyEntry struct {
	msgstore.PagedMessage
	target string
}

// compare orders entries by time, then target, then sequence number: the
// order pages of a query follow, even across targets.
func (e historyEntry) compare(o historyEntry) int {
	if c := e.Cursor.Time.Compare(o.Cursor.Time); c != 0 {
		return c
	}
	if c := strings.Compare(e.target, o.target); c != 0 {
		return c
	}
	return cmp.Compare(e.Cursor.Seq, o.Cursor.Seq)
}

// loadHistoryPage returns the newest q.Limit messages of the targets before
// the query's cursor (or Before), oldest first. It must be called from the
// user goroutine.
func loadHistoryPage(ctx context.Context, net *network, pager msgstore.HistoryPager, targets []string, q adminapi.HistoryQuery) ([]adminapi.HistoryMessage, error) {
	var cursor msgstore.PageCursor
	var cursorTarget string
	hasCursor := q.Cursor != ""
	if hasCursor {
		var err error
		if cursor, cursorTarget, err = msgstore.ParsePageCursor(q.Cursor); err != nil {
			return nil, adminapi.InvalidError("invalid history cursor")
		}
	} else if !q.Before.IsZero() {
		cursor = msgstore.PageCursor{Time: q.Before, Seq: math.MinInt64}
	}

	var all []historyEntry
	for _, target := range targets {
		before := cursor
		if hasCursor {
			// Targets that sort before the cursor's keep the messages at
			// the cursor's time, those after it lose them.
			switch c := strings.Compare(target, cursorTarget); {
			case c < 0:
				before.Seq = math.MaxInt64
			case c > 0:
				before.Seq = math.MinInt64
			}
		}
		page, err := pager.LoadPage(ctx, &msgstore.PageOptions{
			Network: &net.Network,
			Entity:  target,
			Before:  before,
			After:   q.After,
			Limit:   q.Limit,
			From:    q.From,
			Text:    q.Text,
		})
		if err != nil {
			return nil, err
		}
		for _, m := range page {
			all = append(all, historyEntry{PagedMessage: m, target: target})
		}
	}
	slices.SortFunc(all, historyEntry.compare)
	if len(all) > q.Limit {
		all = all[len(all)-q.Limit:]
	}

	out := make([]adminapi.HistoryMessage, 0, len(all))
	for _, e := range all {
		msg := e.Msg
		var from string
		if msg.Prefix != nil {
			from = msg.Prefix.Name
		}
		t := historyTime(msg)
		if t.IsZero() {
			t = e.Cursor.Time
		}
		out = append(out, adminapi.HistoryMessage{
			Time:    t,
			MsgID:   msg.Tags["msgid"],
			Command: msg.Command,
			From:    from,
			Target:  e.target,
			Text:    msg.Params[1],
			Cursor:  msgstore.FormatPageCursor(e.Cursor, e.target),
		})
	}
	return out, nil
}

func historyTime(msg *irc.Message) time.Time {
	t, _ := time.Parse(xirc.ServerTimeLayout, msg.Tags["time"])
	return t
}
