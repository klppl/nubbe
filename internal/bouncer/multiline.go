package bouncer

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"time"

	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/msgstore"
)

// IRCv3 draft/multiline passthrough.
//
// A multiline message is stored as one row per line. Every line carries the
// internal multilineGroupTag, "<index>/<count>/<group id>", and the first
// line carries the msgid. Messages sent to clients never carry the internal
// tag: clients with draft/multiline get a draft/multiline batch, others get
// the separate lines without blank lines (the spec's fallback).

const (
	multilineCap       = "draft/multiline"
	multilineBatchType = "draft/multiline"
	multilineConcatTag = "draft/multiline-concat"
	multilineGroupTag  = "nubbe.im/multiline"

	// multilineDefaultMaxBytes applies when the server omits max-bytes.
	multilineDefaultMaxBytes = 4096
	// multilineHardMaxLines bounds the lines of one multiline message, so
	// that a batch fits in the paced upstream queue (upstreamQueueSize).
	multilineHardMaxLines = 100
)

type multilineLimits struct {
	maxBytes, maxLines int
}

func parseMultilineLimits(v string) multilineLimits {
	l := multilineLimits{maxBytes: multilineDefaultMaxBytes, maxLines: multilineHardMaxLines}
	for _, kv := range strings.Split(v, ",") {
		k, val, _ := strings.Cut(kv, "=")
		n, err := strconv.Atoi(val)
		if err != nil || n <= 0 {
			continue
		}
		switch k {
		case "max-bytes":
			l.maxBytes = n
		case "max-lines":
			l.maxLines = min(n, multilineHardMaxLines)
		}
	}
	return l
}

func (l multilineLimits) String() string {
	return fmt.Sprintf("max-bytes=%d,max-lines=%d", l.maxBytes, l.maxLines)
}

func newMultilineGroupID() string {
	var b [9]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b[:])
}

// tagMultilineGroup marks lines as one stored multiline message. Batch-level
// tags (msgid, time, account) go on the lines; the msgid only on the first.
func tagMultilineGroup(lines []*irc.Message, batchTags irc.Tags) {
	gid := batchTags["msgid"]
	if gid == "" || strings.ContainsAny(gid, "/") {
		gid = newMultilineGroupID()
	}
	for i, line := range lines {
		if line.Tags == nil {
			line.Tags = make(irc.Tags)
		}
		for k, v := range batchTags {
			if k == "msgid" && i > 0 {
				continue
			}
			if k == "batch" || k == "label" {
				continue
			}
			line.Tags[k] = v
		}
		if i > 0 {
			delete(line.Tags, "msgid")
		}
		line.Tags[multilineGroupTag] = fmt.Sprintf("%d/%d/%s", i, len(lines), gid)
	}
}

func parseMultilineGroupTag(v string) (index, count int, gid string, ok bool) {
	parts := strings.SplitN(v, "/", 3)
	if len(parts) != 3 {
		return 0, 0, "", false
	}
	var err1, err2 error
	index, err1 = strconv.Atoi(parts[0])
	count, err2 = strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil || index < 0 || count <= 0 || index >= count {
		return 0, 0, "", false
	}
	return index, count, parts[2], true
}

func multilineText(msg *irc.Message) string {
	if len(msg.Params) < 2 {
		return ""
	}
	return msg.Params[1]
}

func (dc *downstreamConn) multilineEnabled() bool {
	return dc.caps.IsEnabled(multilineCap) && dc.caps.IsEnabled(capBatch)
}

// updateMultilineCap advertises draft/multiline with the upstream server's
// limits when the server has it.
func (dc *downstreamConn) updateMultilineCap(ctx context.Context) {
	if uc := dc.upstream(); uc != nil && uc.caps.IsEnabled(multilineCap) && uc.caps.IsEnabled(capBatch) {
		// Advertise the limits Nubbe enforces: the server's, capped.
		dc.setSupportedCap(ctx, multilineCap, parseMultilineLimits(uc.caps.Available[multilineCap]).String())
	} else {
		dc.unsetSupportedCap(ctx, multilineCap)
	}
}

// sendMultiline sends the lines of one multiline message. openTags are added
// to the opening BATCH; outerBatch, if set, is the batch the message belongs
// to (e.g. chathistory).
func (dc *downstreamConn) sendMultiline(ctx context.Context, lines []*irc.Message, openTags irc.Tags, outerBatch string) {
	if len(lines) == 0 {
		return
	}
	if !dc.multilineEnabled() {
		dc.sendMultilineFallback(ctx, lines, outerBatch)
		return
	}

	first := lines[0]
	tags := make(irc.Tags)
	for k, v := range first.Tags {
		if k == multilineGroupTag || k == multilineConcatTag || k == "batch" {
			continue
		}
		tags[k] = v
	}
	for k, v := range openTags {
		tags[k] = v
	}
	if outerBatch != "" {
		tags["batch"] = outerBatch
	}

	dc.lastBatchRef++
	ref := fmt.Sprintf("%v", dc.lastBatchRef)
	dc.SendMessage(ctx, &irc.Message{
		Tags:    tags,
		Prefix:  first.Prefix,
		Command: "BATCH",
		Params:  []string{"+" + ref, multilineBatchType, first.Params[0]},
	})
	for _, line := range lines {
		lineTags := irc.Tags{"batch": ref}
		if _, ok := line.Tags[multilineConcatTag]; ok {
			lineTags[multilineConcatTag] = ""
		}
		dc.SendMessage(ctx, &irc.Message{
			Tags:    lineTags,
			Prefix:  line.Prefix,
			Command: line.Command,
			Params:  line.Params,
		})
	}
	dc.SendMessage(ctx, &irc.Message{
		Command: "BATCH",
		Params:  []string{"-" + ref},
	})
}

// sendMultilineFallback sends the lines one by one, without blank lines,
// with the msgid on the first line sent only.
func (dc *downstreamConn) sendMultilineFallback(ctx context.Context, lines []*irc.Message, outerBatch string) {
	msgID := ""
	for _, line := range lines {
		if id := line.Tags["msgid"]; id != "" && msgID == "" {
			msgID = id
		}
	}
	for _, line := range lines {
		if multilineText(line) == "" {
			continue
		}
		msg := line.Copy()
		delete(msg.Tags, multilineGroupTag)
		delete(msg.Tags, multilineConcatTag)
		delete(msg.Tags, "msgid")
		if msgID != "" {
			msg.Tags["msgid"] = msgID
			msgID = ""
		}
		if outerBatch != "" {
			msg.Tags["batch"] = outerBatch
		} else {
			delete(msg.Tags, "batch")
		}
		dc.SendMessage(ctx, msg)
	}
}

// sendHistory sends stored messages inside batchRef, regrouping complete
// multiline messages and rendering channel lifecycle events as *buffextras
// NOTICEs when buffextras is enabled for the client. A multiline message cut
// by the query limit is sent as fallback lines.
func (dc *downstreamConn) sendHistory(ctx context.Context, target, batchRef string, history []*irc.Message) {
	buffextras := dc.buffextrasEnabled()
	for i := 0; i < len(history); {
		msg := history[i]
		if buffextras && msg.Command != "PRIVMSG" && msg.Command != "NOTICE" {
			if notice := formatBuffextrasMessage(target, msg); notice != nil {
				notice.Tags["batch"] = batchRef
				dc.SendMessage(ctx, notice)
			}
			i++
			continue
		}
		index, count, gid, ok := parseMultilineGroupTag(msg.Tags[multilineGroupTag])
		if !ok {
			if _, tagged := msg.Tags[multilineGroupTag]; tagged {
				dc.sendMultilineFallback(ctx, history[i:i+1], batchRef)
			} else {
				out := msg.Copy()
				if out.Tags == nil {
					out.Tags = irc.Tags{}
				}
				out.Tags["batch"] = batchRef
				dc.SendMessage(ctx, out)
			}
			i++
			continue
		}

		// Collect the consecutive lines of this group.
		j := i + 1
		for j < len(history) {
			_, _, nextGID, ok := parseMultilineGroupTag(history[j].Tags[multilineGroupTag])
			if !ok || nextGID != gid {
				break
			}
			j++
		}
		group := history[i:j]
		complete := index == 0 && len(group) == count
		for k, line := range group {
			if idx, _, _, _ := parseMultilineGroupTag(line.Tags[multilineGroupTag]); idx != k {
				complete = false
			}
		}
		if complete {
			dc.sendMultiline(ctx, group, nil, batchRef)
		} else {
			dc.sendMultilineFallback(ctx, group, batchRef)
		}
		i = j
	}
}

// stripMultilineTags removes the internal tags from stored messages sent
// outside sendHistory (e.g. search results).
func stripMultilineTags(msgs []*irc.Message) []*irc.Message {
	out := msgs[:0]
	for _, msg := range msgs {
		if _, ok := msg.Tags[multilineGroupTag]; ok {
			if multilineText(msg) == "" {
				continue
			}
			delete(msg.Tags, multilineGroupTag)
			delete(msg.Tags, multilineConcatTag)
		}
		out = append(out, msg)
	}
	return out
}

// Upstream to clients.

type upstreamMultiline struct {
	target   string
	lines    []*irc.Message
	originID uint64
}

// collectMultiline buffers a line of an upstream draft/multiline batch. It
// reports whether the line was buffered.
func (uc *upstreamConn) collectMultiline(batchName string, batch *upstreamBatch, target string, msg *irc.Message, originID uint64) bool {
	if batch == nil || batch.Type != multilineBatchType {
		return false
	}
	if msg.Command != "PRIVMSG" && msg.Command != "NOTICE" {
		return false
	}
	if uc.multiline == nil {
		uc.multiline = make(map[string]*upstreamMultiline)
	}
	ml := uc.multiline[batchName]
	if ml == nil {
		ml = &upstreamMultiline{target: target, originID: originID}
		uc.multiline[batchName] = ml
	}
	if len(ml.lines) >= multilineHardMaxLines {
		return true
	}
	ml.lines = append(ml.lines, msg)
	return true
}

// isMultilineContinuation reports whether a line belongs to a multiline batch
// that already has a line, to send one push notification per message.
func (uc *upstreamConn) isMultilineContinuation(batchName string, batch *upstreamBatch) bool {
	if batch == nil || batch.Type != multilineBatchType || uc.multiline == nil {
		return false
	}
	ml := uc.multiline[batchName]
	return ml != nil && len(ml.lines) > 0
}

// endMultiline produces a complete upstream multiline batch.
func (uc *upstreamConn) endMultiline(ctx context.Context, batchName string, batch upstreamBatch) {
	ml := uc.multiline[batchName]
	delete(uc.multiline, batchName)
	if ml == nil || len(ml.lines) == 0 {
		return
	}
	tagMultilineGroup(ml.lines, batch.Tags)

	originID, label, err := uc.parseLabel(batch.Label)
	if err != nil {
		originID, label = 0, ""
	}
	if originID == 0 {
		originID = ml.originID
	}
	outer := ""
	if batch.Outer != nil && batch.Outer.Label != "" {
		outer = batch.Outer.Name
	}
	uc.produceMultiline(ctx, ml.target, ml.lines, originID, label, outer)
}

// produceMultiline stores a multiline message and sends it to clients, like
// produce does for one message. label, if set, is the origin client's label;
// outerBatch is the labeled-response batch it was already forwarded in.
func (uc *upstreamConn) produceMultiline(ctx context.Context, target string, lines []*irc.Message, originID uint64, label, outerBatch string) {
	var lastID string
	if target != "" {
		fs := msgstore.IsFSStore(uc.user.msgStore)
		for _, line := range lines {
			if fs && multilineText(line) == "" {
				continue // the ZNC log format has no blank lines
			}
			if id := uc.appendLog(ctx, target, line); id != "" {
				lastID = id
			}
		}
	}

	ch := uc.network.channels.Get(target)
	detached := ch != nil && ch.Detached
	blocked, _ := ctx.Value(contextSourceBlockedKey).(bool)
	first := lines[0]

	uc.forEachDownstream(func(dc *downstreamConn) {
		if blocked && !dc.metadataSubs["soju.im/blocked"] {
			return
		}
		echo := dc.id == originID && first.Prefix != nil && uc.isOurNick(first.Prefix.Name)
		if detached || (echo && !dc.caps.IsEnabled(capEchoMessage)) {
			dc.advanceMessageWithID(ctx, first, lastID)
			if dc.id == originID && label != "" && outerBatch == "" {
				dc.FlushBatch(downstreamLabelContextWith(ctx, dc.id, &downstreamLabelContext{label: label}))
			}
			return
		}

		dcCtx := ctx
		var openTags irc.Tags
		labeled := dc.id == originID && label != ""
		switch {
		case labeled && outerBatch != "":
			dcCtx = downstreamLabelContextWith(ctx, dc.id, &downstreamLabelContext{label: label, batch: outerBatch})
		case labeled && dc.multilineEnabled():
			openTags = irc.Tags{"label": label}
			dcCtx = downstreamLabelContextWith(ctx, dc.id, nil)
		case labeled:
			dcCtx = downstreamLabelContextWith(ctx, dc.id, &downstreamLabelContext{label: label})
		default:
			dcCtx = downstreamLabelContextWith(ctx, dc.id, nil)
		}
		dc.sendMultiline(dcCtx, lines, openTags, "")
		if labeled && outerBatch == "" && !dc.multilineEnabled() {
			dc.FlushBatch(dcCtx)
		}
		if lastID != "" && dc.messageSupportsBacklog(first) && !dc.caps.IsEnabled(capDraftChathistory) {
			dc.sendPing(downstreamLabelContextWith(ctx, dc.id, nil), lastID)
		}
	})
}

// Clients to upstream.

type downstreamMultiline struct {
	ref     string
	target  string
	command string
	tags    irc.Tags // client-only tags of the opening BATCH
	label   string
	lines   []*irc.Message
	bytes   int
	limits  multilineLimits
	failed  bool
}

func (dc *downstreamConn) failMultiline(ctx context.Context, b *downstreamMultiline, params ...string) {
	if b != nil {
		if b.failed {
			return
		}
		b.failed = true
	}
	dc.SendMessage(ctx, &irc.Message{
		Prefix:  dc.srv.prefix(),
		Command: "FAIL",
		Params:  append([]string{"BATCH"}, params...),
	})
}

// handleMultilineInput buffers a client's draft/multiline batch. It reports
// whether it handled msg.
func (dc *downstreamConn) handleMultilineInput(ctx context.Context, msg *irc.Message) (bool, error) {
	switch msg.Command {
	case "BATCH":
		if len(msg.Params) == 0 {
			return false, nil
		}
		ref := msg.Params[0]
		if strings.HasPrefix(ref, "+") && len(msg.Params) >= 2 && msg.Params[1] == multilineBatchType {
			if len(msg.Params) < 3 {
				dc.failMultiline(ctx, nil, "MULTILINE_INVALID", "Missing batch target")
				return true, nil
			}
			if !dc.multilineEnabled() || dc.multilineIn != nil {
				dc.failMultiline(ctx, nil, "MULTILINE_INVALID", "Unexpected multiline batch")
				return true, nil
			}
			b := &downstreamMultiline{
				ref:    ref[1:],
				target: msg.Params[2],
				tags:   copyClientTags(msg.Tags),
			}
			if uc := dc.upstream(); uc != nil {
				b.limits = parseMultilineLimits(uc.caps.Available[multilineCap])
			} else {
				b.limits = parseMultilineLimits("")
			}
			// The label applies to the whole batch: answer it at the end.
			if labelCtx := downstreamLabelContextFrom(ctx, dc.id); labelCtx != nil {
				b.label = labelCtx.label
				labelCtx.label = ""
			}
			dc.multilineIn = b
			return true, nil
		}
		if b := dc.multilineIn; b != nil && ref == "-"+b.ref {
			dc.multilineIn = nil
			if labelCtx := downstreamLabelContextFrom(ctx, dc.id); labelCtx != nil {
				labelCtx.label = ""
			}
			return true, dc.flushMultilineInput(ctx, b)
		}
		return false, nil
	case "PRIVMSG", "NOTICE":
		b := dc.multilineIn
		if b == nil || msg.Tags["batch"] != b.ref {
			return false, nil
		}
		if b.failed {
			return true, nil
		}
		var target, text string
		if err := parseMessageParams(msg, &target, &text); err != nil {
			dc.failMultiline(ctx, b, "MULTILINE_INVALID", "Invalid message in batch")
			return true, nil
		}
		if b.command == "" {
			b.command = msg.Command
		}
		_, concat := msg.Tags[multilineConcatTag]
		switch {
		case msg.Command != b.command:
			dc.failMultiline(ctx, b, "MULTILINE_INVALID", "Cannot mix PRIVMSG and NOTICE")
		case dc.casemap(target) != dc.casemap(b.target):
			dc.failMultiline(ctx, b, "MULTILINE_INVALID_TARGET", b.target, target, "Target does not match the batch")
		case concat && text == "":
			dc.failMultiline(ctx, b, "MULTILINE_INVALID", "Blank line with multiline-concat")
		}
		if b.failed {
			return true, nil
		}
		b.bytes += len(text)
		if len(b.lines) > 0 && !concat {
			b.bytes++ // the line feed
		}
		line := &irc.Message{Tags: irc.Tags{}, Command: msg.Command, Params: []string{b.target, text}}
		if concat {
			line.Tags[multilineConcatTag] = ""
		}
		b.lines = append(b.lines, line)
		if b.bytes > b.limits.maxBytes {
			dc.failMultiline(ctx, b, "MULTILINE_MAX_BYTES", strconv.Itoa(b.limits.maxBytes), "Multiline batch too long")
		} else if len(b.lines) > b.limits.maxLines {
			dc.failMultiline(ctx, b, "MULTILINE_MAX_LINES", strconv.Itoa(b.limits.maxLines), "Too many lines in multiline batch")
		}
		return true, nil
	}
	return false, nil
}

func (dc *downstreamConn) flushMultilineInput(ctx context.Context, b *downstreamMultiline) error {
	if b.failed {
		return nil
	}
	blank := true
	for _, line := range b.lines {
		if multilineText(line) != "" {
			blank = false
		}
	}
	if blank {
		dc.failMultiline(ctx, b, "MULTILINE_INVALID", "Multiline batch is empty")
		return nil
	}

	uc := dc.upstream()
	targetCM := dc.casemap(b.target)
	if uc == nil || !uc.caps.IsEnabled(multilineCap) || isServiceNickCM(targetCM) || targetCM == playbackNickCM || uc.network.casemap(b.target) == "nickserv" {
		// Send the lines one by one through the normal path.
		for _, line := range b.lines {
			if multilineText(line) == "" {
				continue
			}
			msg := &irc.Message{Tags: b.tags.Copy(), Command: line.Command, Params: line.Params}
			if err := dc.handleMessageRegistered(ctx, msg); err != nil {
				return err
			}
		}
		return nil
	}

	// Outgoing plugins (e.g. FiSH) see each line.
	if dc.srv.pluginManager() != nil {
		var kept []*irc.Message
		for _, line := range b.lines {
			out := dc.srv.dispatchDownstreamMessage(ctx, dc.user.Username, dc.networkName(), line)
			if out == nil {
				continue
			}
			if out.Command != line.Command || len(out.Params) < 2 || dc.casemap(out.Params[0]) != dc.casemap(b.target) {
				dc.failMultiline(ctx, b, "MULTILINE_INVALID", "Multiline batch rewritten by a plugin")
				return nil
			}
			kept = append(kept, out)
		}
		if len(kept) == 0 {
			return nil
		}
		b.lines = kept
	}

	// Lines go through the paced upstream queue in order. Refuse a batch
	// that would block on a full queue: a timeout would drop its end.
	if len(b.lines)+2 > uc.conn.queueRoom() {
		dc.failMultiline(ctx, b, "MULTILINE_INVALID", "Too many lines waiting for the IRC server, try again later")
		return nil
	}

	labelCtx := &downstreamLabelContext{label: b.label}
	upstreamCtx := downstreamLabelContextWith(ctx, dc.id, labelCtx)
	echo := uc.caps.IsEnabled(capEchoMessage)
	if !echo {
		upstreamCtx = downstreamLabelContextWith(ctx, dc.id, nil)
	}

	ref := "nubbe" + newMultilineGroupID()
	uc.SendMessageLabeled(upstreamCtx, dc.id, &irc.Message{
		Tags:    b.tags.Copy(),
		Command: "BATCH",
		Params:  []string{"+" + ref, multilineBatchType, b.target},
	})
	for _, line := range b.lines {
		tags := irc.Tags{"batch": ref}
		if _, ok := line.Tags[multilineConcatTag]; ok {
			tags[multilineConcatTag] = ""
		}
		uc.SendMessage(ctx, &irc.Message{Tags: tags, Command: line.Command, Params: line.Params})
	}
	uc.SendMessage(ctx, &irc.Message{Command: "BATCH", Params: []string{"-" + ref}})

	if !echo {
		// The server won't echo the batch: produce it here.
		batchTags := b.tags.Copy()
		batchTags["time"] = dc.user.FormatServerTime(time.Now())
		if uc.account != "" {
			batchTags["account"] = uc.account
		}
		prefix := &irc.Prefix{Name: uc.nick, User: uc.username, Host: uc.hostname}
		echoLines := make([]*irc.Message, len(b.lines))
		for i, line := range b.lines {
			echoLines[i] = &irc.Message{Tags: line.Tags.Copy(), Prefix: prefix, Command: line.Command, Params: line.Params}
		}
		tagMultilineGroup(echoLines, batchTags)
		produceCtx := downstreamLabelContextWith(context.TODO(), dc.id, nil)
		uc.produceMultiline(produceCtx, b.target, echoLines, dc.id, b.label, "")
	}

	uc.updateChannelAutoDetach(b.target)
	return nil
}
