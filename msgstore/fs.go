package msgstore

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"git.sr.ht/~sircmpwn/go-bare"
	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/database"
	"github.com/klppl/nubbe/msgstore/znclog"
	"github.com/klppl/nubbe/xirc"
)

var ErrCleanup = errors.New("msgstore cleanup error")

const (
	fsMessageStoreMaxFiles   = 20
	fsMessageStoreMaxTries   = 100
	fsQuarantinePrefix       = ".nubbe-deleted@"
	fsReverseScanChunkSize   = 64 * 1024
	fsListTargetsMaxStatDays = 30
)

func EscapeFilename(unsafe string) (safe string) {
	if unsafe == "." {
		return "-"
	} else if unsafe == ".." {
		return "--"
	} else {
		return strings.NewReplacer("/", "-", "\\", "-").Replace(unsafe)
	}
}

type date struct {
	Year, Month, Day int
}

func newDate(t time.Time) date {
	year, month, day := t.Date()
	return date{year, int(month), day}
}

func (d date) Time() time.Time {
	return time.Date(d.Year, time.Month(d.Month), d.Day, 0, 0, 0, 0, time.Local)
}

type fsMsgID struct {
	Date   date
	Offset bare.Int
}

func (fsMsgID) msgIDType() msgIDType {
	return msgIDFS
}

func parseFSMsgID(s string) (netID int64, entity string, t time.Time, offset int64, err error) {
	var id fsMsgID
	netID, entity, err = ParseMsgID(s, &id)
	if err != nil {
		return 0, "", time.Time{}, 0, err
	}
	return netID, entity, id.Date.Time(), int64(id.Offset), nil
}

func formatFSMsgID(netID int64, entity string, t time.Time, offset int64) string {
	id := fsMsgID{
		Date:   newDate(t),
		Offset: bare.Int(offset),
	}
	return formatMsgID(netID, entity, &id)
}

type fsMessageStoreFile struct {
	*os.File
	lastUse time.Time
}

// fsMessageStore is a per-user on-disk store for IRC messages.
//
// It mimicks the ZNC log layout and format. See the ZNC source:
// https://github.com/znc/znc/blob/master/modules/log.cpp
type fsMessageStore struct {
	root string
	user *database.User

	// Write-only files used by Append
	files map[string]*fsMessageStoreFile // indexed by entity
}

var (
	_ Store            = (*fsMessageStore)(nil)
	_ ChatHistoryStore = (*fsMessageStore)(nil)
	_ SearchStore      = (*fsMessageStore)(nil)
	_ MsgIDStore       = (*fsMessageStore)(nil)
)

func IsFSStore(store Store) bool {
	_, ok := store.(*fsMessageStore)
	return ok
}

func NewFSStore(root string, user *database.User) *fsMessageStore {
	return &fsMessageStore{
		root:  filepath.Join(FSHistoryRoot(root), user.HistoryID),
		user:  user,
		files: make(map[string]*fsMessageStoreFile),
	}
}

func (ms *fsMessageStore) logPath(network *database.Network, entity string, t time.Time) string {
	year, month, day := t.Date()
	filename := fmt.Sprintf("%04d-%02d-%02d.log", year, month, day)
	return filepath.Join(ms.root, network.HistoryID, EscapeFilename(entity), filename)
}

// nextMsgID queries the message ID for the next message to be written to f.
func nextFSMsgID(network *database.Network, entity string, t time.Time, f *os.File) (string, error) {
	offset, err := f.Seek(0, io.SeekEnd)
	if err != nil {
		return "", fmt.Errorf("failed to query next FS message ID: %v", err)
	}
	return formatFSMsgID(network.ID, entity, t, offset), nil
}

func (ms *fsMessageStore) LastMsgID(ctx context.Context, network *database.Network, entity string, t time.Time) (string, error) {
	p := ms.logPath(network, entity, t)
	fi, err := os.Stat(p)
	if os.IsNotExist(err) {
		return formatFSMsgID(network.ID, entity, t, -1), nil
	} else if err != nil {
		return "", fmt.Errorf("failed to query last FS message ID: %v", err)
	}
	return formatFSMsgID(network.ID, entity, t, fi.Size()-1), nil
}

func (ms *fsMessageStore) Append(ctx context.Context, network *database.Network, entity string, msg *irc.Message) (string, error) {
	var t time.Time
	if tag, ok := msg.Tags["time"]; ok {
		var err error
		t, err = time.Parse(xirc.ServerTimeLayout, string(tag))
		if err != nil {
			return "", fmt.Errorf("failed to parse message time tag: %v", err)
		}
		t = t.In(time.Local)
	} else {
		t = time.Now()
	}

	s := znclog.MarshalLine(msg, t)
	if s == "" {
		return "", nil
	}

	f := ms.files[entity]

	// TODO: handle non-monotonic clock behaviour
	path := ms.logPath(network, entity, t)
	if f == nil || f.Name() != path {
		dir := filepath.Dir(path)
		if err := os.MkdirAll(dir, 0750); err != nil {
			return "", fmt.Errorf("failed to create message logs directory %q: %v", dir, err)
		}

		ff, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_APPEND, 0640)
		if err != nil {
			return "", fmt.Errorf("failed to open message log file %q: %v", path, err)
		}

		if f != nil {
			f.Close()
		}
		f = &fsMessageStoreFile{File: ff}
		ms.files[entity] = f
	}

	f.lastUse = time.Now()

	if len(ms.files) > fsMessageStoreMaxFiles {
		entities := make([]string, 0, len(ms.files))
		for name := range ms.files {
			entities = append(entities, name)
		}
		sort.Slice(entities, func(i, j int) bool {
			a, b := entities[i], entities[j]
			return ms.files[a].lastUse.Before(ms.files[b].lastUse)
		})
		entities = entities[0 : len(entities)-fsMessageStoreMaxFiles]
		for _, name := range entities {
			ms.files[name].Close()
			delete(ms.files, name)
		}
	}

	msgID, err := nextFSMsgID(network, entity, t, f.File)
	if err != nil {
		return "", fmt.Errorf("failed to generate message ID: %v", err)
	}

	_, err = fmt.Fprintf(f, "%s\n", s)
	if err != nil {
		return "", fmt.Errorf("failed to log message to %q: %v", f.Name(), err)
	}

	return msgID, nil
}

func (ms *fsMessageStore) Close() error {
	var closeErr error
	for _, f := range ms.files {
		if err := f.Close(); err != nil {
			closeErr = fmt.Errorf("failed to close message store: %v", err)
		}
	}
	return closeErr
}

func (ms *fsMessageStore) parseMessage(line string, network *database.Network, entity string, ref time.Time, events bool) (*irc.Message, time.Time, error) {
	return znclog.UnmarshalLine(line, ms.user, network, entity, ref, events)
}

type dayScanOptions struct {
	network          *database.Network
	entity           string
	day              time.Time
	events           bool
	startOffset      int64 // byte offset to begin at; <0 means 0
	skipFirst        bool  // skip the line starting at startOffset
	requireLineStart bool  // when startOffset > 0, require preceding byte to be '\n'
	reverse          bool  // scan lines from EOF backwards down to minOffset
	maxLines         int   // if >0, inspect at most this many raw lines
}

// scanDayFile reads a single day's log file and invokes visit for each parsed
// message with its byte offset and timestamp. Returning false from visit stops
// scanning. A missing log file is not an error (returns nil without calling visit).
func (ms *fsMessageStore) scanDayFile(opts dayScanOptions, visit func(lineOffset int64, msg *irc.Message, t time.Time) bool) error {
	path := ms.logPath(opts.network, opts.entity, opts.day)
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	defer f.Close()

	var minOffset int64
	if opts.startOffset > 0 {
		if opts.requireLineStart {
			if _, err := f.Seek(opts.startOffset-1, io.SeekStart); err != nil {
				return ErrUnknownMsgID
			}
			var b [1]byte
			if _, err := io.ReadFull(f, b[:]); err != nil || b[0] != '\n' {
				return ErrUnknownMsgID
			}
		} else {
			if _, err := f.Seek(opts.startOffset, io.SeekStart); err != nil {
				return nil
			}
		}
		minOffset = opts.startOffset
	}

	if opts.skipFirst && opts.startOffset >= 0 {
		r := bufio.NewReader(f)
		skipped, err := r.ReadBytes('\n')
		if len(skipped) == 0 && errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		minOffset += int64(len(skipped))
	}

	emitLine := func(lineOffset int64, raw []byte) (bool, error) {
		raw = bytes.TrimSuffix(raw, []byte{'\n'})
		raw = bytes.TrimSuffix(raw, []byte{'\r'})
		msg, t, err := ms.parseMessage(string(raw), opts.network, opts.entity, opts.day, opts.events)
		if err != nil {
			return false, err
		}
		if msg == nil {
			return true, nil
		}
		msg.Tags["msgid"] = formatFSMsgID(opts.network.ID, opts.entity, opts.day, lineOffset)
		return visit(lineOffset, msg, t), nil
	}

	if opts.reverse {
		fi, err := f.Stat()
		if err != nil {
			return err
		}
		end := fi.Size()
		if end <= minOffset {
			return nil
		}

		chunkBuf := make([]byte, fsReverseScanChunkSize)
		var tail []byte
		firstChunk := true
		linesRead := 0

		for end > minOffset {
			start := max(minOffset, end-int64(len(chunkBuf)))
			n := int(end - start)
			if _, err := f.ReadAt(chunkBuf[:n], start); err != nil && !errors.Is(err, io.EOF) {
				return err
			}

			var buf []byte
			if len(tail) == 0 {
				buf = chunkBuf[:n]
			} else {
				buf = make([]byte, n+len(tail))
				copy(buf, chunkBuf[:n])
				copy(buf[n:], tail)
				tail = nil
			}

			if firstChunk {
				firstChunk = false
				if len(buf) > 0 && buf[len(buf)-1] == '\n' {
					buf = buf[:len(buf)-1]
				}
			}

			for {
				idx := bytes.LastIndexByte(buf, '\n')
				if idx < 0 {
					break
				}
				lineOffset := start + int64(idx+1)
				more, err := emitLine(lineOffset, buf[idx+1:])
				if err != nil {
					return err
				}
				linesRead++
				if !more || (opts.maxLines > 0 && linesRead >= opts.maxLines) {
					return nil
				}
				buf = buf[:idx]
			}

			if start == minOffset {
				if len(buf) > 0 {
					if _, err := emitLine(start, buf); err != nil {
						return err
					}
				}
				break
			}
			tail = append(tail[:0], buf...)
			end = start
		}
		return nil
	}

	if opts.skipFirst && opts.startOffset >= 0 {
		if _, err := f.Seek(minOffset, io.SeekStart); err != nil {
			return err
		}
	}

	r := bufio.NewReader(f)
	offset := minOffset
	linesRead := 0
	for {
		line, err := r.ReadBytes('\n')
		if len(line) > 0 {
			lineOffset := offset
			offset += int64(len(line))
			more, parseErr := emitLine(lineOffset, line)
			if parseErr != nil {
				return parseErr
			}
			linesRead++
			if !more || (opts.maxLines > 0 && linesRead >= opts.maxLines) {
				return nil
			}
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

func makeMessageFilter(from, text string, chatOnly bool) func(*irc.Message) bool {
	needle := strings.ToLower(text)
	return func(msg *irc.Message) bool {
		if chatOnly && (msg.Command != "PRIVMSG" && msg.Command != "NOTICE" || len(msg.Params) < 2) {
			return false
		}
		if from != "" && (msg.Prefix == nil || msg.Prefix.Name != from) {
			return false
		}
		if needle != "" && (len(msg.Params) < 2 || !strings.Contains(strings.ToLower(msg.Params[1]), needle)) {
			return false
		}
		return true
	}
}

func (ms *fsMessageStore) parseMessagesBefore(ref time.Time, end time.Time, options *LoadMessageOptions, afterOffset int64, selector func(m *irc.Message) bool) ([]*irc.Message, error) {
	if options.Limit <= 0 {
		return nil, nil
	}
	var history []*irc.Message
	err := ms.scanDayFile(dayScanOptions{
		network:     options.Network,
		entity:      options.Entity,
		day:         ref,
		events:      options.Events,
		startOffset: afterOffset,
		skipFirst:   afterOffset >= 0,
		reverse:     true,
	}, func(_ int64, msg *irc.Message, t time.Time) bool {
		if !t.Before(ref) {
			return true
		}
		if !t.After(end) {
			return false
		}
		if selector != nil && !selector(msg) {
			return true
		}
		history = append(history, msg)
		return len(history) < options.Limit
	})
	if err != nil {
		return nil, fmt.Errorf("failed to parse messages before ref: %w", err)
	}
	slices.Reverse(history)
	return history, nil
}

func (ms *fsMessageStore) parseMessagesAfter(ref time.Time, end time.Time, options *LoadMessageOptions, selector func(m *irc.Message) bool) ([]*irc.Message, error) {
	if options.Limit <= 0 {
		return nil, nil
	}
	var history []*irc.Message
	err := ms.scanDayFile(dayScanOptions{
		network:     options.Network,
		entity:      options.Entity,
		day:         ref,
		events:      options.Events,
		startOffset: -1,
	}, func(_ int64, msg *irc.Message, t time.Time) bool {
		if !t.After(ref) {
			return true
		}
		if !t.Before(end) {
			return false
		}
		if selector != nil && !selector(msg) {
			return true
		}
		history = append(history, msg)
		return len(history) < options.Limit
	})
	if err != nil {
		return nil, fmt.Errorf("failed to parse messages after ref: %w", err)
	}
	return history, nil
}

func (ms *fsMessageStore) getBeforeTime(ctx context.Context, start time.Time, end time.Time, options *LoadMessageOptions, selector func(m *irc.Message) bool) ([]*irc.Message, error) {
	if start.IsZero() {
		start = time.Now()
	} else {
		start = start.In(time.Local)
	}
	end = end.In(time.Local)
	messages := make([]*irc.Message, options.Limit)
	remaining := options.Limit
	tries := 0
	for remaining > 0 && tries < fsMessageStoreMaxTries && end.Before(start) {
		parseOptions := *options
		parseOptions.Limit = remaining
		buf, err := ms.parseMessagesBefore(start, end, &parseOptions, -1, selector)
		if err != nil {
			return nil, err
		}
		if len(buf) == 0 {
			tries++
		} else {
			tries = 0
		}
		copy(messages[remaining-len(buf):], buf)
		remaining -= len(buf)
		year, month, day := start.Date()
		start = time.Date(year, month, day, 0, 0, 0, 0, start.Location()).Add(-1)

		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}

	return messages[remaining:], nil
}

func (ms *fsMessageStore) LoadBeforeTime(ctx context.Context, start time.Time, end time.Time, options *LoadMessageOptions) ([]*irc.Message, error) {
	return ms.getBeforeTime(ctx, start, end, options, nil)
}

func (ms *fsMessageStore) getAfterTime(ctx context.Context, start time.Time, end time.Time, options *LoadMessageOptions, selector func(m *irc.Message) bool) ([]*irc.Message, error) {
	start = start.In(time.Local)
	if end.IsZero() {
		end = time.Now()
	} else {
		end = end.In(time.Local)
	}
	var messages []*irc.Message
	remaining := options.Limit
	tries := 0
	for remaining > 0 && tries < fsMessageStoreMaxTries && start.Before(end) {
		parseOptions := *options
		parseOptions.Limit = remaining
		buf, err := ms.parseMessagesAfter(start, end, &parseOptions, selector)
		if err != nil {
			return nil, err
		}
		if len(buf) == 0 {
			tries++
		} else {
			tries = 0
		}
		messages = append(messages, buf...)
		remaining -= len(buf)
		year, month, day := start.Date()
		start = time.Date(year, month, day+1, 0, 0, 0, 0, start.Location())

		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	return messages, nil
}

func (ms *fsMessageStore) LoadAfterTime(ctx context.Context, start time.Time, end time.Time, options *LoadMessageOptions) ([]*irc.Message, error) {
	return ms.getAfterTime(ctx, start, end, options, nil)
}

func (ms *fsMessageStore) LoadLatestID(ctx context.Context, id string, options *LoadMessageOptions) ([]*irc.Message, error) {
	var afterTime time.Time
	var afterOffset int64
	if id != "" {
		var idNet int64
		var idEntity string
		var err error
		idNet, idEntity, afterTime, afterOffset, err = parseFSMsgID(id)
		if err != nil {
			return nil, err
		}
		if idNet != options.Network.ID || idEntity != options.Entity {
			return nil, fmt.Errorf("cannot find message ID: message ID doesn't match network/entity")
		}
	}

	history := make([]*irc.Message, options.Limit)
	t := time.Now()
	remaining := options.Limit
	tries := 0
	for remaining > 0 && tries < fsMessageStoreMaxTries && !truncateDay(t).Before(afterTime) {
		var offset int64 = -1
		if afterOffset >= 0 && truncateDay(t).Equal(afterTime) {
			offset = afterOffset
		}

		parseOptions := *options
		parseOptions.Limit = remaining
		buf, err := ms.parseMessagesBefore(t, time.Time{}, &parseOptions, offset, nil)
		if err != nil {
			return nil, err
		}
		if len(buf) == 0 {
			tries++
		} else {
			tries = 0
		}
		copy(history[remaining-len(buf):], buf)
		remaining -= len(buf)
		year, month, day := t.Date()
		t = time.Date(year, month, day, 0, 0, 0, 0, t.Location()).Add(-1)

		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}

	return history[remaining:], nil
}

func (ms *fsMessageStore) ListTargets(ctx context.Context, network *database.Network, start, end time.Time, limit int, events bool) ([]ChatHistoryTarget, error) {
	start = start.In(time.Local)
	end = end.In(time.Local)
	rootPath := filepath.Join(ms.root, network.HistoryID)
	targetEntries, err := os.ReadDir(rootPath)
	if os.IsNotExist(err) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}

	lo, hi := start, end
	if hi.Before(lo) {
		lo, hi = hi, lo
	}

	var targets []ChatHistoryTarget
	for _, entry := range targetEntries {
		target := entry.Name()
		// target is already escaped here
		targetPath := filepath.Join(rootPath, target)
		t, err := latestTargetModTime(targetPath, lo, hi)
		if err != nil {
			return nil, err
		}

		// The timestamps we get from logs have second granularity
		t = truncateSecond(t)

		// Filter out targets that don't fulfill the time bounds
		if !isTimeBetween(t, start, end) {
			continue
		}

		targets = append(targets, ChatHistoryTarget{
			Name:          target,
			LatestMessage: t,
		})

		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}

	// Sort targets by latest message time, backwards or forwards depending on
	// the order of the time bounds
	sort.SliceStable(targets, func(i, j int) bool {
		t1, t2 := targets[i].LatestMessage, targets[j].LatestMessage
		if start.Before(end) {
			return t1.Before(t2)
		}
		return t1.After(t2)
	})

	// Truncate the result if necessary
	if len(targets) > limit {
		targets = targets[:limit]
	}

	return targets, nil
}

// latestTargetModTime returns the modification time of the newest log file in
// targetPath. For small bounded date ranges up to the present, it stats only
// the date files in [lo, hi] without reading the directory. Otherwise it reads
// directory names without per-file stats and stats only the latest day file.
func latestTargetModTime(targetPath string, lo, hi time.Time) (time.Time, error) {
	today := truncateDay(time.Now())
	if !lo.IsZero() && !hi.IsZero() && !hi.Before(today) {
		startDay := truncateDay(lo)
		endDay := truncateDay(hi)
		if endDay.After(today) {
			endDay = today
		}
		if !endDay.Before(startDay) && endDay.Sub(startDay) <= fsListTargetsMaxStatDays*24*time.Hour {
			for d := endDay; !d.Before(startDay); d = d.AddDate(0, 0, -1) {
				fi, err := os.Stat(filepath.Join(targetPath, d.Format("2006-01-02")+".log"))
				if err == nil {
					return fi.ModTime(), nil
				}
				if !os.IsNotExist(err) {
					return time.Time{}, err
				}
			}
			return time.Time{}, nil
		}
	}

	entries, err := os.ReadDir(targetPath)
	if err != nil {
		return time.Time{}, err
	}
	// os.ReadDir returns entries sorted by name; the last YYYY-MM-DD.log is the newest day.
	for i := len(entries) - 1; i >= 0; i-- {
		if _, ok := parseLogDayFilename(entries[i].Name()); !ok {
			continue
		}
		info, err := entries[i].Info()
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return time.Time{}, err
		}
		return info.ModTime(), nil
	}
	var latest time.Time
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return time.Time{}, err
		}
		if info.ModTime().After(latest) {
			latest = info.ModTime()
		}
	}
	return latest, nil
}

func parseLogDayFilename(name string) (time.Time, bool) {
	dayStr, ok := strings.CutSuffix(name, ".log")
	if !ok || len(dayStr) != len("2006-01-02") {
		return time.Time{}, false
	}
	day, err := time.ParseInLocation("2006-01-02", dayStr, time.Local)
	if err != nil {
		return time.Time{}, false
	}
	return day, true
}

// targetLogDayBounds returns the earliest and latest day log files for entity,
// or ok=false if the target has no log files.
func (ms *fsMessageStore) targetLogDayBounds(network *database.Network, entity string) (oldest, newest time.Time, ok bool, err error) {
	dir := filepath.Join(ms.root, network.HistoryID, EscapeFilename(entity))
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return time.Time{}, time.Time{}, false, nil
	} else if err != nil {
		return time.Time{}, time.Time{}, false, err
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		if day, valid := parseLogDayFilename(entry.Name()); valid {
			oldest = day
			ok = true
			break
		}
	}
	if !ok {
		return time.Time{}, time.Time{}, false, nil
	}
	for i := len(entries) - 1; i >= 0; i-- {
		if entries[i].IsDir() {
			continue
		}
		if day, valid := parseLogDayFilename(entries[i].Name()); valid {
			newest = day
			break
		}
	}
	return oldest, newest, true, nil
}

// FindMsgID implements MsgIDStore. The filesystem store does not keep the
// msgid tags of upstream messages: it only knows the store-local IDs it puts
// on the history lines it returns.
func (ms *fsMessageStore) FindMsgID(ctx context.Context, network *database.Network, entity, msgID string) (*irc.Message, error) {
	netID, idEntity, day, offset, err := parseFSMsgID(msgID)
	if err != nil || netID != network.ID || idEntity != entity || offset < 0 {
		return nil, ErrUnknownMsgID
	}
	var found *irc.Message
	err = ms.scanDayFile(dayScanOptions{
		network:          network,
		entity:           entity,
		day:              day,
		events:           true,
		startOffset:      offset,
		requireLineStart: true,
		maxLines:         1,
	}, func(_ int64, msg *irc.Message, _ time.Time) bool {
		found = msg
		return false
	})
	if err != nil || found == nil {
		return nil, ErrUnknownMsgID
	}
	found.Tags["msgid"] = msgID
	return found, nil
}

func (ms *fsMessageStore) Search(ctx context.Context, network *database.Network, opts *SearchMessageOptions) ([]*irc.Message, error) {
	selector := makeMessageFilter(opts.From, opts.Text, false)
	loadOptions := LoadMessageOptions{
		Network: network,
		Entity:  opts.In,
		Limit:   opts.Limit,
	}

	oldest, newest, hasLogs, err := ms.targetLogDayBounds(network, opts.In)
	if err != nil {
		return nil, err
	}
	if !hasLogs {
		return nil, nil
	}

	if !opts.Start.IsZero() {
		end := opts.End
		if end.IsZero() {
			end = time.Now()
		} else {
			end = end.In(time.Local)
		}
		newestBound := newest.AddDate(0, 0, 1)
		if newestBound.Before(end) {
			end = newestBound
		}
		return ms.getAfterTime(ctx, opts.Start, end, &loadOptions, selector)
	}

	// Stop early once we pass the oldest available log day (or start bound).
	lowerBound := oldest.Add(-time.Nanosecond)
	return ms.getBeforeTime(ctx, opts.End, lowerBound, &loadOptions, selector)
}

func isHistoryArchive(name string) bool {
	return strings.HasPrefix(name, fsQuarantinePrefix)
}

// QuarantineUserHistory moves a deleted users logs out of the active layout.
// The returned function restores the directory if database deletion fails.
func QuarantineUserHistory(root, historyID string) (restore func() error, err error) {
	if historyID == "" {
		return nil, fmt.Errorf("missing history account ID")
	}
	source := filepath.Join(FSHistoryRoot(root), historyID)
	if _, err := os.Lstat(source); errors.Is(err, os.ErrNotExist) {
		return func() error { return nil }, nil
	} else if err != nil {
		return nil, err
	}
	archive, err := os.MkdirTemp(root, fsQuarantinePrefix)
	if err != nil {
		return nil, err
	}
	history := filepath.Join(archive, "history")
	if err := os.Rename(source, history); err != nil {
		os.Remove(archive)
		return nil, err
	}
	return func() error {
		if err := os.Rename(history, source); err != nil {
			return err
		}
		return os.Remove(archive)
	}, nil
}

func truncateDay(t time.Time) time.Time {
	year, month, day := t.Date()
	return time.Date(year, month, day, 0, 0, 0, 0, t.Location())
}

func truncateSecond(t time.Time) time.Time {
	year, month, day := t.Date()
	return time.Date(year, month, day, t.Hour(), t.Minute(), t.Second(), 0, t.Location())
}

func isTimeBetween(t, start, end time.Time) bool {
	if end.Before(start) {
		end, start = start, end
	}
	return start.Before(t) && t.Before(end)
}

// DeleteMessagesBefore deletes log files with dates before the given cutoff date.
func DeleteMessagesBefore(root string, before time.Time) error {
	cutoff := before.Format("2006-01-02")
	err := walkHistoryFiles(root, func(path, _, _, day string) error {
		if day >= cutoff {
			return nil
		}
		return os.Remove(path)
	})
	if err != nil {
		return err
	}

	if err := cleanupEmptyDirs(root); err != nil {
		return fmt.Errorf("%w: %w", ErrCleanup, err)
	}

	return nil
}

// walkHistoryFiles visits the date logs managed by filesystem retention.
func walkHistoryFiles(root string, visit func(path, userID, networkID, day string) error) error {
	return filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		if d.IsDir() && filepath.Dir(path) == filepath.Clean(root) && isHistoryArchive(d.Name()) {
			return filepath.SkipDir
		}
		if !d.Type().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		parts := strings.Split(rel, string(filepath.Separator))
		if len(parts) != 4 {
			return nil
		}
		name := d.Name()
		const layout = "2006-01-02.log"
		if len(name) != len(layout) {
			return nil
		}
		if _, err := time.Parse(layout, name); err != nil {
			return nil
		}

		return visit(path, parts[0], parts[1], name[:10])
	})
}

// cleanupEmptyDirs deletes empty directories under root.
func cleanupEmptyDirs(root string) error {
	// Recursively delete empty directories, but keep the root directory even if it's empty
	_, err := cleanupEmptyDirsRecursively(root, true)
	return err
}

// cleanupEmptyDirsRecursively deletes empty directories under dir, and returns whether dir is empty after cleanup
func cleanupEmptyDirsRecursively(dir string, keep bool) (bool, error) {
	f, err := os.Open(dir)
	if err != nil {
		return false, fmt.Errorf("failed to open %q: %w", dir, err)
	}
	defer f.Close()

	// Assume the directory is empty until we find a non-directory entry
	empty := true
	var errs []error
	for {
		// Read directory entries in batches to avoid buffering large directories
		entries, err := f.ReadDir(64)
		if err != nil && err != io.EOF {
			errs = append(errs, fmt.Errorf("failed to read %q: %w", dir, err))
			empty = false
			break
		}

		for _, entry := range entries {
			if !entry.IsDir() || (keep && isHistoryArchive(entry.Name())) {
				empty = false
				continue
			}

			entryEmpty, err := cleanupEmptyDirsRecursively(filepath.Join(dir, entry.Name()), false)
			if err != nil {
				errs = append(errs, err)
				empty = false
				continue
			}

			// the current directory is only empty if all subdirectories are empty
			empty = empty && entryEmpty
		}

		// f.ReadDir returns io.EOF at the end of the directory, break the loop
		if err == io.EOF {
			break
		}
	}

	if empty && !keep {
		if err := os.Remove(dir); err != nil {
			errs = append(errs, fmt.Errorf("failed to remove %q: %w", dir, err))
			empty = false
		}
	}

	return empty, errors.Join(errs...)
}
