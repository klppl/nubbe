package msgstore

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/database"
)

// PageCursor is a stable position in one target's history: a message time
// and a sequence number that orders messages sharing that time (the row ID
// in the db store, the line offset in the day file in the fs store).
//
// A message is before the cursor when its time is before Time, or equal to
// it with a lower sequence number. Seq math.MaxInt64 thus includes every
// message at Time, and Seq math.MinInt64 none.
type PageCursor struct {
	Time time.Time
	Seq  int64
}

// Precedes reports whether a message at (t, seq) is before c.
func (c PageCursor) Precedes(t time.Time, seq int64) bool {
	return t.Before(c.Time) || (t.Equal(c.Time) && seq < c.Seq)
}

// PageOptions selects one page of PRIVMSG and NOTICE messages.
type PageOptions struct {
	Network *database.Network
	Entity  string
	// Before is the upper bound (excluded); a zero Time means none.
	Before PageCursor
	// After is the lower bound (excluded); zero means none.
	After time.Time
	Limit int
	From  string
	Text  string
}

// PagedMessage is a message with its own cursor: the cursor of the oldest
// message of a page loads the next older page.
type PagedMessage struct {
	Msg    *irc.Message
	Cursor PageCursor
}

// HistoryPager is a chat history store that pages with a PageCursor, so
// that messages sharing a timestamp are never skipped at a page boundary.
type HistoryPager interface {
	// LoadPage returns the newest Limit matching messages before the
	// cursor, oldest first.
	LoadPage(ctx context.Context, options *PageOptions) ([]PagedMessage, error)
}

var (
	_ HistoryPager = (*dbMessageStore)(nil)
	_ HistoryPager = (*fsMessageStore)(nil)
)

func (ms *dbMessageStore) LoadPage(ctx context.Context, options *PageOptions) ([]PagedMessage, error) {
	opts := database.MessagePageOptions{
		BeforeTime: options.Before.Time,
		BeforeID:   options.Before.Seq,
		AfterTime:  options.After,
		Limit:      options.Limit,
		Sender:     options.From,
		Text:       options.Text,
	}
	rows, err := ms.db.ListMessagePage(ctx, options.Network.ID, options.Entity, &opts)
	if err != nil {
		return nil, err
	}
	out := make([]PagedMessage, len(rows))
	for i, row := range rows {
		out[i] = PagedMessage{Msg: row.Msg, Cursor: PageCursor{Time: row.Time, Seq: row.ID}}
	}
	return out, nil
}

// LoadPage reads the target's day files from the newest down. Lines are
// ordered by time, then by offset within their day file.
func (ms *fsMessageStore) LoadPage(ctx context.Context, options *PageOptions) ([]PagedMessage, error) {
	if options.Limit <= 0 {
		return nil, nil
	}
	dir := filepath.Join(ms.root, options.Network.HistoryID, EscapeFilename(options.Entity))
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	var days []time.Time
	for _, e := range entries {
		name, ok := strings.CutSuffix(e.Name(), ".log")
		if !ok || e.IsDir() {
			continue
		}
		day, err := time.ParseInLocation("2006-01-02", name, time.Local)
		if err != nil {
			continue
		}
		days = append(days, day)
	}
	slices.SortFunc(days, func(a, b time.Time) int { return b.Compare(a) })

	text := strings.ToLower(options.Text)
	keep := func(msg *irc.Message) bool {
		if msg.Command != "PRIVMSG" && msg.Command != "NOTICE" || len(msg.Params) < 2 {
			return false
		}
		if options.From != "" && (msg.Prefix == nil || msg.Prefix.Name != options.From) {
			return false
		}
		return text == "" || strings.Contains(strings.ToLower(msg.Params[1]), text)
	}

	var out []PagedMessage
	for _, day := range days {
		dayEnd := day.AddDate(0, 0, 1)
		if !options.Before.Time.IsZero() && !day.Before(options.Before.Time.Add(time.Nanosecond)) {
			continue // the whole day is after the cursor
		}
		if !options.After.IsZero() && !dayEnd.After(options.After) {
			break
		}
		page, err := ms.loadDayPage(day, options, keep)
		if err != nil {
			return nil, err
		}
		out = append(page, out...)
		if len(out) >= options.Limit {
			break
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	if len(out) > options.Limit {
		out = out[len(out)-options.Limit:]
	}
	return out, nil
}

// loadDayPage returns the matching lines of one day file, oldest first.
func (ms *fsMessageStore) loadDayPage(day time.Time, options *PageOptions, keep func(*irc.Message) bool) ([]PagedMessage, error) {
	f, err := os.Open(ms.logPath(options.Network, options.Entity, day))
	if os.IsNotExist(err) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	defer f.Close()

	var out []PagedMessage
	sc := bufio.NewScanner(f)
	var offset int64
	for sc.Scan() {
		lineOffset := offset
		offset += int64(len(sc.Bytes())) + 1
		msg, t, err := ms.parseMessage(sc.Text(), options.Network, options.Entity, day, false)
		if err != nil {
			return nil, err
		}
		if msg == nil || !keep(msg) {
			continue
		}
		if !options.After.IsZero() && !t.After(options.After) {
			continue
		}
		if !options.Before.Time.IsZero() && !options.Before.Precedes(t, lineOffset) {
			continue
		}
		msg.Tags["msgid"] = formatFSMsgID(options.Network.ID, options.Entity, day, lineOffset)
		out = append(out, PagedMessage{Msg: msg, Cursor: PageCursor{Time: t, Seq: lineOffset}})
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("failed to read %q: %v", f.Name(), err)
	}
	return out, nil
}

// FormatPageCursor encodes a cursor and the target it belongs to as an
// opaque string for clients.
func FormatPageCursor(c PageCursor, target string) string {
	return fmt.Sprintf("%d.%d.%s", c.Time.UnixNano(), c.Seq, target)
}

// ParsePageCursor decodes FormatPageCursor.
func ParsePageCursor(s string) (PageCursor, string, error) {
	parts := strings.SplitN(s, ".", 3)
	if len(parts) != 3 {
		return PageCursor{}, "", fmt.Errorf("invalid page cursor")
	}
	nanos, err1 := strconv.ParseInt(parts[0], 10, 64)
	seq, err2 := strconv.ParseInt(parts[1], 10, 64)
	if err1 != nil || err2 != nil {
		return PageCursor{}, "", fmt.Errorf("invalid page cursor")
	}
	return PageCursor{Time: time.Unix(0, nanos), Seq: seq}, parts[2], nil
}
