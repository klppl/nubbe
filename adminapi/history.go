package adminapi

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"
)

// History limits shared by every transport.
const (
	// MaxHistoryLimit caps the messages one history query returns.
	MaxHistoryLimit = 1000
	// DefaultHistoryLimit is used when a query has no limit.
	DefaultHistoryLimit = 100
	// MaxHistoryExport caps the messages one export writes.
	MaxHistoryExport = 50000
)

// ErrHistoryUnavailable reports that the message store keeps no searchable
// history (the in-memory store, or message-store disabled).
var ErrHistoryUnavailable = InvalidError("history browsing needs the db or fs message store")

// HistoryTarget is a channel or nick with stored history.
type HistoryTarget struct {
	Name          string    `json:"name"`
	LatestMessage time.Time `json:"latest_message"`
}

// HistoryMessage is one stored PRIVMSG or NOTICE.
type HistoryMessage struct {
	Time    time.Time `json:"time"`
	MsgID   string    `json:"msgid,omitempty"`
	Command string    `json:"command"`
	From    string    `json:"from"`
	Target  string    `json:"target"`
	Text    string    `json:"text"`
	// Cursor is an opaque position: pass the oldest message's cursor as
	// HistoryQuery.Cursor to load the next older page. Unlike a time, it
	// never skips messages that share a timestamp.
	Cursor string `json:"cursor,omitempty"`
}

// HistoryQuery selects stored messages of one network.
//
// Without Text and From, it browses Target: it returns the newest Limit
// messages before Before (now when zero) and after After, oldest first. With
// Text or From, it searches Target, or every target when Target is empty.
// Cursor, a HistoryMessage.Cursor from an earlier page of the same query,
// replaces Before.
type HistoryQuery struct {
	Target string
	Text   string
	From   string
	Before time.Time
	After  time.Time
	Cursor string
	Limit  int
	// Export marks the pages of ExportHistory: the first one (without a
	// cursor) is recorded in the audit log as a history export.
	Export bool
}

// IsSearch reports whether q is a search rather than a browse.
func (q HistoryQuery) IsSearch() bool { return q.Text != "" || q.From != "" }

// Normalize checks q and fills in the default limit.
func (q *HistoryQuery) Normalize() error {
	if q.Limit == 0 {
		q.Limit = DefaultHistoryLimit
	}
	if q.Limit < 0 || q.Limit > MaxHistoryLimit {
		return InvalidError(fmt.Sprintf("limit must be between 1 and %d", MaxHistoryLimit))
	}
	if !q.IsSearch() && q.Target == "" {
		return InvalidError("a target is required to browse history")
	}
	if !q.Before.IsZero() && !q.After.IsZero() && !q.After.Before(q.Before) {
		return InvalidError("after must be before before")
	}
	return nil
}

// HistoryService reads a user's stored history. Callers must only pass the
// authenticated user's own username unless they are the server operator.
type HistoryService interface {
	ListHistoryTargets(ctx context.Context, username string, networkID int64) ([]HistoryTarget, error)
	// QueryHistory returns messages oldest first.
	QueryHistory(ctx context.Context, username string, networkID int64, q HistoryQuery) ([]HistoryMessage, error)
	// HistoryUsage applies the current expiry to the preview when proposedExpiry
	// is empty. A proposed duration of "0" previews disabling expiry.
	HistoryUsage(ctx context.Context, username, proposedExpiry string) (HistoryUsage, error)
}

// HistoryFormats lists the export formats.
var HistoryFormats = []string{"text", "json"}

// ExportHistory writes the messages selected by q, oldest first, in format
// "text" or "json". It pages backwards from q.Before, so a browse export holds
// the newest max messages (MaxHistoryExport when max is 0). It returns the
// number of messages written.
func ExportHistory(ctx context.Context, svc HistoryService, username string, networkID int64, q HistoryQuery, format string, max int, w io.Writer) (int, error) {
	if format != "text" && format != "json" {
		return 0, InvalidError(fmt.Sprintf("unknown export format %q (want text or json)", format))
	}
	if max <= 0 || max > MaxHistoryExport {
		max = MaxHistoryExport
	}
	q.Limit = min(MaxHistoryLimit, max)
	q.Export = true
	if err := q.Normalize(); err != nil {
		return 0, err
	}
	var pages [][]HistoryMessage
	total := 0
	for total < max {
		q.Limit = min(MaxHistoryLimit, max-total)
		page, err := svc.QueryHistory(ctx, username, networkID, q)
		if err != nil {
			return 0, err
		}
		if len(page) == 0 {
			break
		}
		pages = append(pages, page)
		total += len(page)
		if len(page) < q.Limit {
			break
		}
		if page[0].Cursor != "" {
			q.Cursor = page[0].Cursor
		} else {
			// A service without cursors: page by time.
			oldest := page[0].Time
			if !q.Before.IsZero() && !oldest.Before(q.Before) {
				break
			}
			q.Before = oldest
		}
	}

	if format == "json" {
		msgs := make([]HistoryMessage, 0, total)
		for i := len(pages) - 1; i >= 0; i-- {
			msgs = append(msgs, pages[i]...)
		}
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return total, enc.Encode(msgs)
	}
	for i := len(pages) - 1; i >= 0; i-- {
		for _, msg := range pages[i] {
			if _, err := io.WriteString(w, FormatHistoryLine(msg, q.Target == "")+"\n"); err != nil {
				return 0, err
			}
		}
	}
	return total, nil
}

// FormatHistoryLine formats msg as a plain-text log line. withTarget adds
// the target, for results that span several targets.
func FormatHistoryLine(msg HistoryMessage, withTarget bool) string {
	var b strings.Builder
	b.WriteString("[")
	b.WriteString(msg.Time.UTC().Format("2006-01-02 15:04:05"))
	b.WriteString("] ")
	if withTarget {
		b.WriteString(msg.Target)
		b.WriteString(" ")
	}
	text := msg.Text
	if action, ok := ctcpAction(text); ok {
		fmt.Fprintf(&b, "* %s %s", msg.From, action)
	} else if msg.Command == "NOTICE" {
		fmt.Fprintf(&b, "-%s- %s", msg.From, text)
	} else {
		fmt.Fprintf(&b, "<%s> %s", msg.From, text)
	}
	return b.String()
}

func ctcpAction(text string) (string, bool) {
	rest, ok := strings.CutPrefix(text, "\x01ACTION ")
	if !ok {
		return "", false
	}
	return strings.TrimSuffix(rest, "\x01"), true
}

// HistoryUsage reports stored messages and the subset matching an expiry policy.
type HistoryUsage struct {
	Store           string           `json:"store"`
	ExpirySupported bool             `json:"expiry_supported"`
	Cutoff          *time.Time       `json:"cutoff,omitempty"`
	Totals          HistoryCounts    `json:"totals"`
	Networks        []HistoryNetwork `json:"networks"`
}

type HistoryCounts struct {
	Messages        int64 `json:"messages"`
	Bytes           int64 `json:"bytes"`
	ExpiredMessages int64 `json:"expired_messages"`
	ExpiredBytes    int64 `json:"expired_bytes"`
}

type HistoryNetwork struct {
	Username string `json:"username"`
	Network  string `json:"network"`
	HistoryCounts
}
