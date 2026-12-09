package msgstore

import (
	"context"
	"errors"
	"time"

	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/database"
	"github.com/klppl/nubbe/xirc"
)

// ErrUnknownMsgID is returned by MsgIDStore.FindMsgID when no stored message
// carries the msgid.
var ErrUnknownMsgID = errors.New("unknown message ID")

// MsgIDStore is a chat history store that can find a message by the msgid
// tag clients see on it.
type MsgIDStore interface {
	ChatHistoryStore

	// FindMsgID returns the stored message with the given msgid tag in the
	// target, or ErrUnknownMsgID.
	FindMsgID(ctx context.Context, network *database.Network, entity, msgID string) (*irc.Message, error)
}

// HistoryBound is one end of a chat history query: a time, and when the
// client named a message, that message's msgid.
type HistoryBound struct {
	Time  time.Time
	MsgID string
}

// ResolveMsgID turns a msgid into a bound at the time of that message.
func ResolveMsgID(ctx context.Context, store MsgIDStore, network *database.Network, entity, msgID string) (HistoryBound, error) {
	msg, err := store.FindMsgID(ctx, network, entity, msgID)
	if err != nil {
		return HistoryBound{}, err
	}
	t, err := time.Parse(xirc.ServerTimeLayout, msg.Tags["time"])
	if err != nil {
		return HistoryBound{}, ErrUnknownMsgID
	}
	return HistoryBound{Time: t, MsgID: msgID}, nil
}

// msgIDSlack is how many extra messages a msgid query loads, to see past
// other messages stored with the same timestamp as the referenced one.
const msgIDSlack = 64

// msgIDTimeSlack widens a time bound so that messages stored with the same
// timestamp as a referenced message are loaded, then trimmed by msgid.
const msgIDTimeSlack = time.Millisecond

func messageTime(msg *irc.Message) time.Time {
	t, _ := time.Parse(xirc.ServerTimeLayout, msg.Tags["time"])
	return t
}

func indexMsgID(msgs []*irc.Message, msgID string) int {
	for i, msg := range msgs {
		if msg.Tags["msgid"] == msgID {
			return i
		}
	}
	return -1
}

// LoadAfter loads up to options.Limit messages after start and before end,
// oldest first. Both bounds are excluded, except that start is included when
// inclusive is set and it names a message. A zero end means now.
func LoadAfter(ctx context.Context, store ChatHistoryStore, start, end HistoryBound, inclusive bool, options *LoadMessageOptions) ([]*irc.Message, error) {
	limit := options.Limit
	opts := *options
	startTime, endTime := start.Time, end.Time
	if endTime.IsZero() {
		endTime = time.Now()
	}
	if start.MsgID != "" {
		startTime = startTime.Add(-msgIDTimeSlack)
		opts.Limit += msgIDSlack
	}
	if end.MsgID != "" {
		endTime = endTime.Add(msgIDTimeSlack)
		opts.Limit += msgIDSlack
	}

	msgs, err := store.LoadAfterTime(ctx, startTime, endTime, &opts)
	if err != nil {
		return nil, err
	}

	if start.MsgID != "" {
		if i := indexMsgID(msgs, start.MsgID); i >= 0 {
			if !inclusive {
				i++
			}
			msgs = msgs[i:]
		} else {
			msgs = filterTime(msgs, func(t time.Time) bool {
				return t.After(start.Time) || (inclusive && t.Equal(start.Time))
			})
		}
	}
	if end.MsgID != "" {
		if i := indexMsgID(msgs, end.MsgID); i >= 0 {
			msgs = msgs[:i]
		} else {
			msgs = filterTime(msgs, func(t time.Time) bool { return t.Before(end.Time) })
		}
	}
	if len(msgs) > limit {
		msgs = msgs[:limit]
	}
	return msgs, nil
}

// LoadBefore loads up to options.Limit messages before start and after end,
// oldest first. Both bounds are excluded. A zero end means no lower bound.
func LoadBefore(ctx context.Context, store ChatHistoryStore, start, end HistoryBound, options *LoadMessageOptions) ([]*irc.Message, error) {
	limit := options.Limit
	opts := *options
	startTime, endTime := start.Time, end.Time
	if start.MsgID != "" {
		startTime = startTime.Add(msgIDTimeSlack)
		opts.Limit += msgIDSlack
	}
	if end.MsgID != "" {
		endTime = endTime.Add(-msgIDTimeSlack)
		opts.Limit += msgIDSlack
	}

	msgs, err := store.LoadBeforeTime(ctx, startTime, endTime, &opts)
	if err != nil {
		return nil, err
	}

	if start.MsgID != "" {
		if i := indexMsgID(msgs, start.MsgID); i >= 0 {
			msgs = msgs[:i]
		} else {
			msgs = filterTime(msgs, func(t time.Time) bool { return t.Before(start.Time) })
		}
	}
	if end.MsgID != "" {
		if i := indexMsgID(msgs, end.MsgID); i >= 0 {
			msgs = msgs[i+1:]
		} else {
			msgs = filterTime(msgs, func(t time.Time) bool { return t.After(end.Time) })
		}
	}
	if len(msgs) > limit {
		msgs = msgs[len(msgs)-limit:]
	}
	return msgs, nil
}

func filterTime(msgs []*irc.Message, keep func(t time.Time) bool) []*irc.Message {
	var out []*irc.Message
	for _, msg := range msgs {
		if keep(messageTime(msg)) {
			out = append(out, msg)
		}
	}
	return out
}
