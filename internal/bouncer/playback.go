package bouncer

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/msgstore"
)

// ZNC playback compatibility: the znc.in/playback capability and the
// *playback service, used by clients such as Textual, WeeChat (zncplayback)
// and AdiIRC. A client that enables the capability gets no automatic backlog
// on connect and asks for it with "PLAY <buffers> <from> [to]" instead.

const playbackNickCM = "*playback"

// playbackTargetLimit caps how many buffers one PLAY replays.
const playbackTargetLimit = 1000

var playbackPrefix = &irc.Prefix{Name: "*playback", User: serviceNick, Host: serviceNick}

func (dc *downstreamConn) playbackSupported() bool {
	if dc.network == nil {
		return false
	}
	_, ok := dc.user.msgStore.(msgstore.ChatHistoryStore)
	return ok
}

func (dc *downstreamConn) handlePlaybackPRIVMSG(ctx context.Context, text string) {
	reply := func(format string, args ...interface{}) {
		sendServicePRIVMSGFrom(ctx, dc, playbackPrefix, fmt.Sprintf(format, args...))
	}
	if !dc.playbackSupported() {
		if dc.network == nil {
			reply("Playback needs a connection for one network (username/network)")
		} else {
			reply("Playback needs a message store with chat history")
		}
		return
	}

	fields := strings.Fields(text)
	if len(fields) == 0 {
		fields = []string{"HELP"}
	}
	switch strings.ToUpper(fields[0]) {
	case "PLAY":
		if len(fields) < 2 || len(fields) > 4 {
			reply("Usage: PLAY <buffer[,buffer…]> [from] [to]")
			return
		}
		var from, to time.Time
		var err error
		if len(fields) > 2 {
			if from, err = parsePlaybackTime(fields[2]); err != nil {
				reply("Invalid from timestamp: %v", fields[2])
				return
			}
		}
		if len(fields) > 3 {
			if to, err = parsePlaybackTime(fields[3]); err != nil {
				reply("Invalid to timestamp: %v", fields[3])
				return
			}
		}
		if err := dc.playback(ctx, strings.Split(fields[1], ","), from, to); err != nil {
			dc.logger.Error("failed to play back history", "err", err)
			reply("Failed to play back history")
		}
	case "CLEAR":
		// Nubbe keeps one history for all clients, so there is no
		// per-client buffer to clear. Accept the command silently, as
		// clients send it after a playback.
	case "LIST":
		store := dc.user.msgStore.(msgstore.ChatHistoryStore)
		targets, err := store.ListTargets(ctx, &dc.network.Network, time.Now(), time.Time{}, playbackTargetLimit, dc.buffextrasEnabled())
		if err != nil {
			dc.logger.Error("failed to list playback buffers", "err", err)
			reply("Failed to list buffers")
			return
		}
		sort.Slice(targets, func(i, j int) bool { return targets[i].Name < targets[j].Name })
		for _, target := range targets {
			reply("%s %s", target.Name, formatPlaybackTime(target.LatestMessage))
		}
		if len(targets) == 0 {
			reply("No buffers")
		}
	case "HELP":
		reply("PLAY <buffer[,buffer…]> [from] [to]: replay messages between two Unix timestamps; buffers may use * and ? wildcards")
		reply("LIST: list buffers with the time of their latest message")
		reply("CLEAR <buffer>: accepted for compatibility; history is shared and kept")
	default:
		reply("Unknown command %q; try HELP", fields[0])
	}
}

func parsePlaybackTime(s string) (time.Time, error) {
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || f < 0 {
		return time.Time{}, fmt.Errorf("invalid timestamp %q", s)
	}
	if f == 0 {
		return time.Time{}, nil
	}
	sec, frac := math.Modf(f)
	return time.Unix(int64(sec), int64(frac*1e9)), nil
}

func formatPlaybackTime(t time.Time) string {
	return strconv.FormatFloat(float64(t.UnixMilli())/1000, 'f', 3, 64)
}

// playback replays the PRIVMSG and NOTICE messages stored after from and
// before to (both excluded; zero means no bound) for the buffers matching
// one of the masks, the latest backlogLimit messages per buffer.
func (dc *downstreamConn) playback(ctx context.Context, masks []string, from, to time.Time) error {
	net := dc.network
	store := dc.user.msgStore.(msgstore.ChatHistoryStore)

	ctx, cancel := context.WithTimeout(ctx, backlogTimeout)
	defer cancel()

	if to.IsZero() {
		to = time.Now()
	}
	if !from.Before(to) {
		return nil
	}

	for i, mask := range masks {
		masks[i] = net.casemap(mask)
	}

	// A buffer has messages in range only if its latest message is after
	// from.
	buffextras := dc.buffextrasEnabled()
	targets, err := store.ListTargets(ctx, &net.Network, from, time.Now().Add(time.Second), playbackTargetLimit, buffextras)
	if err != nil {
		return err
	}
	for _, target := range targets {
		name := target.Name
		matched := false
		for _, mask := range masks {
			if playbackMaskMatch(mask, net.casemap(name)) {
				matched = true
				break
			}
		}
		if !matched {
			continue
		}
		if ch := net.channels.Get(name); ch != nil && ch.Detached {
			continue
		}

		history, err := store.LoadBeforeTime(ctx, to, from, &msgstore.LoadMessageOptions{
			Network: &net.Network,
			Entity:  net.casemap(name),
			Limit:   backlogLimit,
			Events:  buffextras,
		})
		if err != nil {
			return err
		}
		if len(history) == 0 {
			continue
		}
		dc.SendBatch(ctx, "chathistory", []string{name}, nil, func(batchRef string) {
			dc.sendHistory(ctx, name, batchRef, history)
		})
	}
	return nil
}

// playbackMaskMatch matches a casemapped buffer name against a casemapped
// mask where * matches any run of characters and ? any one character.
func playbackMaskMatch(mask, name string) bool {
	if mask == "*" {
		return true
	}
	m, n := []rune(mask), []rune(name)
	// Iterative wildcard matching with backtracking to the last *.
	mi, ni, star, mark := 0, 0, -1, 0
	for ni < len(n) {
		switch {
		case mi < len(m) && (m[mi] == '?' || m[mi] == n[ni]):
			mi++
			ni++
		case mi < len(m) && m[mi] == '*':
			star, mark = mi, ni
			mi++
		case star >= 0:
			mi = star + 1
			mark++
			ni = mark
		default:
			return false
		}
	}
	for mi < len(m) && m[mi] == '*' {
		mi++
	}
	return mi == len(m)
}
