package engine

import (
	"maps"
	"slices"
	"strings"

	"github.com/klppl/nubbe/internal/engineproto"
	"github.com/klppl/nubbe/xirc"
	"gopkg.in/irc.v4"
)

type tracker struct {
	engineproto.SessionState
	casemap     xirc.CaseMapping
	server      string
	listingCaps bool
}

func newTracker() tracker {
	return tracker{
		SessionState: engineproto.SessionState{
			Registration:  []string{},
			CapsAvailable: make(map[string]string),
			CapsEnabled:   []string{},
			Channels:      []string{},
			Away:          new(bool),
		},
		casemap: xirc.CaseMappingRFC1459,
	}
}

func (t tracker) clone() tracker {
	t.Registration = slices.Clone(t.Registration)
	t.CapsAvailable = maps.Clone(t.CapsAvailable)
	t.CapsEnabled = slices.Clone(t.CapsEnabled)
	t.Channels = slices.Clone(t.Channels)
	return t
}

func (t *tracker) isSelf(nick string) bool {
	return t.Nick != "" && t.casemap(t.Nick) == t.casemap(nick)
}

func (t *tracker) track(line string, msg *irc.Message) {
	if msg == nil {
		return
	}
	params := msg.Params
	if len(params) == 0 {
		return
	}
	self := msg.Prefix != nil && t.isSelf(msg.Prefix.Name)
	switch msg.Command {
	case "001":
		t.Nick = params[0]
		if msg.Prefix != nil {
			t.server = msg.Prefix.Name
		}
		t.Registration = []string{line}
	case "002", "003", "004", "396", "005", "221":
		t.addRegistration(msg.Command, line)
		switch msg.Command {
		case "005":
			for _, param := range params[1:] {
				if value, ok := strings.CutPrefix(param, "CASEMAPPING="); ok {
					if cm := xirc.ParseCaseMapping(value); cm != nil {
						t.casemap = cm
					}
				} else if param == "-CASEMAPPING" {
					t.casemap = xirc.CaseMappingRFC1459
				}
			}
		case "221":
			if len(params) >= 2 {
				t.applyModes(params[1])
			}
		}
	case "NICK":
		if self {
			t.Nick = params[0]
		}
	case "MODE":
		if len(params) >= 2 && t.isSelf(params[0]) {
			t.applyModes(params[1])
		}
	case "JOIN":
		if self {
			for _, channel := range strings.Split(params[0], ",") {
				t.removeChannel(channel)
				t.Channels = append(t.Channels, channel)
			}
		}
	case "PART":
		if self {
			for _, channel := range strings.Split(params[0], ",") {
				t.removeChannel(channel)
			}
		}
	case "KICK":
		if len(params) >= 2 {
			channels := strings.Split(params[0], ",")
			for i, nick := range strings.Split(params[1], ",") {
				if t.isSelf(nick) {
					if len(channels) == 1 {
						t.removeChannel(channels[0])
					} else if i < len(channels) {
						t.removeChannel(channels[i])
					}
				}
			}
		}
	case "CAP":
		t.trackCaps(params)
	case "900":
		if len(params) >= 3 {
			t.Account = params[2]
		}
	case "901":
		t.Account = ""
	case "305", "306": // RPL_UNAWAY, RPL_NOWAWAY
		// A new value each time: clones share the pointer
		away := msg.Command == "306"
		t.Away = &away
	case "ACCOUNT":
		if self {
			t.Account = params[0]
			if t.Account == "*" {
				t.Account = ""
			}
		}
	}
}

// addRegistration records a registration line to replay on resume. A later
// 221 (user modes) or 396 (displayed host) supersedes the earlier one, so
// the list does not grow with every mode or host change.
func (t *tracker) addRegistration(command, line string) {
	if command == "221" || command == "396" {
		for i, prev := range t.Registration {
			if msg, err := irc.ParseMessage(prev); err == nil && msg.Command == command {
				t.Registration[i] = line
				return
			}
		}
	}
	t.Registration = append(t.Registration, line)
}

func (t *tracker) removeChannel(name string) {
	key := t.casemap(name)
	t.Channels = slices.DeleteFunc(t.Channels, func(channel string) bool {
		return t.casemap(channel) == key
	})
}

func (t *tracker) applyModes(change string) {
	modes := []rune(strings.TrimPrefix(t.UserModes, "+"))
	add := true
	for _, mode := range change {
		switch mode {
		case '+', '-':
			add = mode == '+'
		default:
			if i := slices.Index(modes, mode); add && i < 0 {
				modes = append(modes, mode)
			} else if !add && i >= 0 {
				modes = slices.Delete(modes, i, i+1)
			}
		}
	}
	t.UserModes = ""
	if len(modes) > 0 {
		slices.Sort(modes)
		t.UserModes = "+" + string(modes)
	}
}

func (t *tracker) trackCaps(params []string) {
	if len(params) < 3 {
		return
	}
	command := strings.ToUpper(params[1])
	if command == "LS" {
		if !t.listingCaps {
			clear(t.CapsAvailable)
		}
		t.listingCaps = len(params) > 3 && params[2] == "*"
	}
	for _, token := range strings.Fields(params[len(params)-1]) {
		token, remove := strings.CutPrefix(token, "-")
		name, value, _ := strings.Cut(token, "=")
		switch command {
		case "LS", "NEW":
			t.CapsAvailable[name] = value
		case "ACK":
			i := slices.Index(t.CapsEnabled, name)
			if remove && i >= 0 {
				t.CapsEnabled = slices.Delete(t.CapsEnabled, i, i+1)
			} else if !remove && i < 0 {
				t.CapsEnabled = append(t.CapsEnabled, name)
			}
		case "DEL":
			delete(t.CapsAvailable, name)
			t.CapsEnabled = slices.DeleteFunc(t.CapsEnabled, func(cap string) bool {
				return cap == name
			})
		}
	}
}
