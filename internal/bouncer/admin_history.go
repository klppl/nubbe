package bouncer

import (
	"context"
	"slices"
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

func (s *adminService) QueryHistory(ctx context.Context, username string, networkID int64, q adminapi.HistoryQuery) ([]adminapi.HistoryMessage, error) {
	if err := q.Normalize(); err != nil {
		return nil, err
	}
	return withNetwork(ctx, s, username, networkID, func(ctx context.Context, net *network) ([]adminapi.HistoryMessage, error) {
		store, err := historyStore(net)
		if err != nil {
			return nil, err
		}
		if q.Target != "" {
			q.Target = net.casemap(q.Target)
		}
		var msgs []*irc.Message
		if q.IsSearch() {
			msgs, err = searchHistory(ctx, net, store, q)
		} else {
			before := q.Before
			if before.IsZero() {
				before = time.Now()
			}
			after := q.After
			if after.IsZero() {
				after = time.Unix(0, 0)
			}
			msgs, err = store.LoadBeforeTime(ctx, before, after, &msgstore.LoadMessageOptions{
				Network: &net.Network,
				Entity:  q.Target,
				Limit:   q.Limit,
			})
		}
		if err != nil {
			return nil, err
		}
		return historyMessages(msgs, q.Target), nil
	})
}

// searchHistory must be called from the user goroutine.
func searchHistory(ctx context.Context, net *network, store msgstore.ChatHistoryStore, q adminapi.HistoryQuery) ([]*irc.Message, error) {
	search, ok := store.(msgstore.SearchStore)
	if !ok {
		return nil, adminapi.ErrHistoryUnavailable
	}
	opts := msgstore.SearchMessageOptions{
		Start: q.After,
		End:   q.Before,
		Limit: q.Limit,
		From:  q.From,
		Text:  q.Text,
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
	var all []*irc.Message
	for _, target := range targets {
		o := opts
		o.In = target
		l, err := search.Search(ctx, &net.Network, &o)
		if err != nil {
			return nil, err
		}
		for _, msg := range l {
			if msg.Tags == nil {
				msg.Tags = irc.Tags{}
			}
			{
				// Keep the stored target, which can differ from the
				// message's first parameter for private messages.
				msg.Tags["nubbe-target"] = target
			}
		}
		all = append(all, l...)
	}
	slices.SortStableFunc(all, func(a, b *irc.Message) int {
		return historyTime(a).Compare(historyTime(b))
	})
	if len(all) > q.Limit {
		all = all[len(all)-q.Limit:]
	}
	return all, nil
}

func historyTime(msg *irc.Message) time.Time {
	t, _ := time.Parse(xirc.ServerTimeLayout, msg.Tags["time"])
	return t
}

func historyMessages(msgs []*irc.Message, target string) []adminapi.HistoryMessage {
	out := make([]adminapi.HistoryMessage, 0, len(msgs))
	for _, msg := range msgs {
		if msg == nil || len(msg.Params) < 2 || (msg.Command != "PRIVMSG" && msg.Command != "NOTICE") {
			continue
		}
		t := target
		if v, ok := msg.Tags["nubbe-target"]; ok {
			t = v
		}
		var from string
		if msg.Prefix != nil {
			from = msg.Prefix.Name
		}
		out = append(out, adminapi.HistoryMessage{
			Time:    historyTime(msg),
			MsgID:   msg.Tags["msgid"],
			Command: msg.Command,
			From:    from,
			Target:  t,
			Text:    msg.Params[1],
		})
	}
	return out
}
