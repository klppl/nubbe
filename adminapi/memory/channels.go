package memory

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/klppl/nubbe/adminapi"
)

// channelTypes are the channel name prefixes accepted by the in-memory
// service.
const channelTypes = "#&+!"

func casemapChannel(name string) string {
	return strings.ToLower(name)
}

func filterOrDefault(s *string, def string) string {
	if s == nil {
		return def
	}
	return *s
}

func validFilter(s string) bool {
	switch s {
	case "default", "none", "highlight", "message":
		return true
	}
	return false
}

func validateChannelParams(p adminapi.ChannelParams) error {
	if p.Key != nil && strings.ContainsAny(*p.Key, " ,\r\n\x00") {
		return adminapi.InvalidError("invalid channel key")
	}
	for _, f := range []*string{p.RelayDetached, p.ReattachOn, p.DetachOn} {
		if f != nil && !validFilter(*f) {
			return adminapi.InvalidError(fmt.Sprintf("unknown filter: %q", *f))
		}
	}
	if p.DetachAfter != nil && *p.DetachAfter < 0 {
		return adminapi.InvalidError("detach-after must not be negative")
	}
	return nil
}

func applyChannelParams(ch *adminapi.Channel, p adminapi.ChannelParams) {
	if p.Key != nil {
		ch.Key = *p.Key
	}
	if p.Detached != nil {
		ch.Detached = *p.Detached
	}
	ch.RelayDetached = filterOrDefault(p.RelayDetached, ch.RelayDetached)
	ch.ReattachOn = filterOrDefault(p.ReattachOn, ch.ReattachOn)
	ch.DetachOn = filterOrDefault(p.DetachOn, ch.DetachOn)
	if p.DetachAfter != nil {
		ch.DetachAfter = *p.DetachAfter
	}
}

// networkChannels returns the network's channel list. s.mu must be held.
func (s *Service) networkChannels(username string, networkID int64) (*userEntry, []*adminapi.ChannelStatus, error) {
	entry, ok := s.users[username]
	if !ok {
		return nil, nil, adminapi.ErrNotFound
	}
	if _, ok := entry.networks[networkID]; !ok {
		return nil, nil, adminapi.ErrNotFound
	}
	return entry, entry.channels[networkID], nil
}

func findChannel(l []*adminapi.ChannelStatus, name string) int {
	nameCM := casemapChannel(name)
	return slices.IndexFunc(l, func(ch *adminapi.ChannelStatus) bool {
		return casemapChannel(ch.Name) == nameCM
	})
}

func channelNotFound(name string) error {
	return fmt.Errorf("unknown channel %q: %w", name, adminapi.ErrNotFound)
}

func (s *Service) ListChannels(ctx context.Context, username string, networkID int64) ([]adminapi.ChannelStatus, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	_, l, err := s.networkChannels(username, networkID)
	if err != nil {
		return nil, err
	}
	out := make([]adminapi.ChannelStatus, 0, len(l))
	for _, ch := range l {
		out = append(out, *ch)
	}
	slices.SortStableFunc(out, func(a, b adminapi.ChannelStatus) int {
		return strings.Compare(strings.ReplaceAll(a.Name, "#", ""), strings.ReplaceAll(b.Name, "#", ""))
	})
	return out, nil
}

func (s *Service) GetChannel(ctx context.Context, username string, networkID int64, name string) (*adminapi.ChannelStatus, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	_, l, err := s.networkChannels(username, networkID)
	if err != nil {
		return nil, err
	}
	i := findChannel(l, name)
	if i < 0 {
		return nil, channelNotFound(name)
	}
	cp := *l[i]
	return &cp, nil
}

func (s *Service) CreateChannel(ctx context.Context, username string, networkID int64, name string, p adminapi.ChannelParams) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if name == "" || strings.ContainsAny(name, " ,\x07") {
		return adminapi.InvalidError(fmt.Sprintf("invalid channel name: %v", name))
	}
	if !strings.ContainsRune(channelTypes, rune(name[0])) {
		return adminapi.InvalidError(fmt.Sprintf("not a channel name: %v", name))
	}
	if err := validateChannelParams(p); err != nil {
		return err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	entry, l, err := s.networkChannels(username, networkID)
	if err != nil {
		return err
	}
	if findChannel(l, name) >= 0 {
		return adminapi.InvalidError(fmt.Sprintf("channel %q already exists", name))
	}

	ch := &adminapi.ChannelStatus{Channel: adminapi.Channel{
		Name:          name,
		RelayDetached: "default",
		ReattachOn:    "default",
		DetachOn:      "default",
	}}
	applyChannelParams(&ch.Channel, p)
	if entry.networks[networkID].State == adminapi.Connected {
		// Simulate a successful JOIN
		ch.Joined = true
		ch.Members = 1
	}

	if entry.channels == nil {
		entry.channels = make(map[int64][]*adminapi.ChannelStatus)
	}
	entry.channels[networkID] = append(l, ch)
	return nil
}

func (s *Service) UpdateChannel(ctx context.Context, username string, networkID int64, name string, p adminapi.ChannelParams) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := validateChannelParams(p); err != nil {
		return err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	_, l, err := s.networkChannels(username, networkID)
	if err != nil {
		return err
	}
	i := findChannel(l, name)
	if i < 0 {
		return channelNotFound(name)
	}
	applyChannelParams(&l[i].Channel, p)
	return nil
}

func (s *Service) DeleteChannel(ctx context.Context, username string, networkID int64, name string) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	entry, l, err := s.networkChannels(username, networkID)
	if err != nil {
		return err
	}
	i := findChannel(l, name)
	if i < 0 {
		return channelNotFound(name)
	}
	entry.channels[networkID] = slices.Delete(l, i, i+1)
	return nil
}

// SetChannelState updates simulated live channel state for tests and
// previews.
func (s *Service) SetChannelState(username string, networkID int64, name string, joined bool, topic string, members int) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	_, l, err := s.networkChannels(username, networkID)
	if err != nil {
		return err
	}
	i := findChannel(l, name)
	if i < 0 {
		return channelNotFound(name)
	}
	l[i].Joined = joined
	l[i].Topic = topic
	l[i].Members = members
	return nil
}
