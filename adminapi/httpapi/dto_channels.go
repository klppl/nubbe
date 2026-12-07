package httpapi

import (
	"time"

	"github.com/klppl/nubbe/adminapi"
)

// Channel is the JSON representation of adminapi.Channel. The channel key is
// never returned, only whether one is set.
type Channel struct {
	Name          string `json:"name"`
	HasKey        bool   `json:"has_key"`
	Detached      bool   `json:"detached"`
	RelayDetached string `json:"relay_detached"`
	ReattachOn    string `json:"reattach_on"`
	// DetachAfter is a Go duration string, e.g. "1h30m0s"; "0s" disables
	// auto-detach.
	DetachAfter string `json:"detach_after"`
	DetachOn    string `json:"detach_on"`
}

// ChannelStatus is the JSON representation of adminapi.ChannelStatus.
type ChannelStatus struct {
	Channel
	Joined  bool   `json:"joined"`
	Topic   string `json:"topic"`
	Members int    `json:"members"`
}

// ChannelParams is the JSON representation of adminapi.ChannelParams.
type ChannelParams struct {
	Key           *string `json:"key,omitempty"`
	Detached      *bool   `json:"detached,omitempty"`
	RelayDetached *string `json:"relay_detached,omitempty"`
	ReattachOn    *string `json:"reattach_on,omitempty"`
	// DetachAfter is a Go duration string, e.g. "30m".
	DetachAfter *string `json:"detach_after,omitempty"`
	DetachOn    *string `json:"detach_on,omitempty"`
}

// CreateChannelRequest is the JSON body for
// POST /v1/users/{username}/networks/{id}/channels.
type CreateChannelRequest struct {
	Name string `json:"name"`
	ChannelParams
}

// FromChannelStatus converts a channel status to its JSON representation.
func FromChannelStatus(ch adminapi.ChannelStatus) ChannelStatus {
	return ChannelStatus{
		Channel: Channel{
			Name:          ch.Name,
			HasKey:        ch.Key != "",
			Detached:      ch.Detached,
			RelayDetached: ch.RelayDetached,
			ReattachOn:    ch.ReattachOn,
			DetachAfter:   ch.DetachAfter.String(),
			DetachOn:      ch.DetachOn,
		},
		Joined:  ch.Joined,
		Topic:   ch.Topic,
		Members: ch.Members,
	}
}

// toAPI converts back to the service type. The key is not transmitted: a
// channel with a key gets a placeholder so that callers can tell it is set.
func (ch ChannelStatus) toAPI() adminapi.ChannelStatus {
	dur, _ := time.ParseDuration(ch.DetachAfter)
	out := adminapi.ChannelStatus{
		Channel: adminapi.Channel{
			Name:          ch.Name,
			Detached:      ch.Detached,
			RelayDetached: ch.RelayDetached,
			ReattachOn:    ch.ReattachOn,
			DetachAfter:   dur,
			DetachOn:      ch.DetachOn,
		},
		Joined:  ch.Joined,
		Topic:   ch.Topic,
		Members: ch.Members,
	}
	if ch.HasKey {
		out.Key = RedactedKey
	}
	return out
}

// RedactedKey stands in for a channel key the JSON API doesn't disclose.
const RedactedKey = "********"

func fromChannelParams(p adminapi.ChannelParams) ChannelParams {
	out := ChannelParams{
		Key:           p.Key,
		Detached:      p.Detached,
		RelayDetached: p.RelayDetached,
		ReattachOn:    p.ReattachOn,
		DetachOn:      p.DetachOn,
	}
	if p.DetachAfter != nil {
		s := p.DetachAfter.String()
		out.DetachAfter = &s
	}
	return out
}

func (p ChannelParams) toAPI() (adminapi.ChannelParams, error) {
	out := adminapi.ChannelParams{
		Key:           p.Key,
		Detached:      p.Detached,
		RelayDetached: p.RelayDetached,
		ReattachOn:    p.ReattachOn,
		DetachOn:      p.DetachOn,
	}
	if p.DetachAfter != nil {
		dur, err := time.ParseDuration(*p.DetachAfter)
		if err != nil {
			return out, adminapi.InvalidError("invalid detach_after duration (format: 0, 300s, 22h30m, ...)")
		}
		out.DetachAfter = &dur
	}
	return out, nil
}
