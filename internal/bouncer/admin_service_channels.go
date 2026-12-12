package bouncer

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/database"
	"github.com/klppl/nubbe/xirc"
)

// Channel management. BouncerServ "channel status|create|update|delete", the
// web admin UI and the JSON API all go through these methods.

// channelNotFoundError reports an unknown saved channel. It matches
// adminapi.ErrNotFound and keeps BouncerServ's message.
type channelNotFoundError struct {
	name string
}

func (e *channelNotFoundError) Error() string { return fmt.Sprintf("unknown channel %q", e.name) }
func (e *channelNotFoundError) Unwrap() error { return adminapi.ErrNotFound }

// channelServiceError formats an error returned by the channel methods for
// BouncerServ: validation and not-found errors are returned as-is.
func channelServiceError(err error, format string, args ...any) error {
	if errors.Is(err, adminapi.ErrNotFound) {
		return err
	}
	return serviceError(err, format, args...)
}

func filterString(f database.MessageFilter) string {
	switch f {
	case database.FilterNone:
		return "none"
	case database.FilterHighlight:
		return "highlight"
	case database.FilterMessage:
		return "message"
	default:
		return "default"
	}
}

func channelFromRecord(ch *database.Channel) adminapi.Channel {
	return adminapi.Channel{
		Name:          ch.Name,
		Key:           ch.Key,
		Detached:      ch.Detached,
		RelayDetached: filterString(ch.RelayDetached),
		ReattachOn:    filterString(ch.ReattachOn),
		DetachAfter:   ch.DetachAfter,
		DetachOn:      filterString(ch.DetachOn),
	}
}

// liveChannelStatus must be called from the user goroutine.
func liveChannelStatus(net *network, ch *database.Channel) adminapi.ChannelStatus {
	st := adminapi.ChannelStatus{Channel: channelFromRecord(ch)}
	if net.conn != nil {
		if uch := net.conn.channels.Get(ch.Name); uch != nil {
			st.Joined = true
			st.Topic = uch.Topic
			st.Members = uch.Members.Len()
		}
	}
	return st
}

func sortChannelStatuses(l []adminapi.ChannelStatus) {
	// Same order as BouncerServ has always used.
	slices.SortStableFunc(l, func(a, b adminapi.ChannelStatus) int {
		return strings.Compare(strings.ReplaceAll(a.Name, "#", ""), strings.ReplaceAll(b.Name, "#", ""))
	})
}

// applyChannelParams validates p and applies it to ch. Detached is left to the
// caller, since changing it has side effects.
func applyChannelParams(ch *database.Channel, p adminapi.ChannelParams) error {
	if p.Key != nil {
		if strings.ContainsAny(*p.Key, " ,\r\n\x00") {
			return adminapi.InvalidError("invalid channel key")
		}
		ch.Key = *p.Key
	}
	for _, f := range []struct {
		src *string
		dst *database.MessageFilter
	}{
		{p.RelayDetached, &ch.RelayDetached},
		{p.ReattachOn, &ch.ReattachOn},
		{p.DetachOn, &ch.DetachOn},
	} {
		if f.src == nil {
			continue
		}
		filter, err := parseFilter(*f.src)
		if err != nil {
			return adminapi.InvalidError(err.Error())
		}
		*f.dst = filter
	}
	if p.DetachAfter != nil {
		if *p.DetachAfter < 0 {
			return adminapi.InvalidError("detach-after must not be negative")
		}
		ch.DetachAfter = *p.DetachAfter
	}
	return nil
}

// validateChannelName checks a channel name the way downstream JOINs are
// checked. It must be called from the user goroutine.
func validateChannelName(net *network, name string) error {
	if name == "" || strings.ContainsAny(name, illegalChanChars) {
		return adminapi.InvalidError(fmt.Sprintf("invalid channel name: %v", name))
	}
	chanTypes := stdChannelTypes
	if net.conn != nil {
		chanTypes = net.conn.availableChannelTypes
	}
	if !strings.ContainsRune(chanTypes, rune(name[0])) {
		return adminapi.InvalidError(fmt.Sprintf("not a channel name: %v", name))
	}
	return nil
}

// withNetwork runs fn on the goroutine of username with the network id. It
// returns errUserNotLoaded if the user isn't running.
func withNetwork[T any](ctx context.Context, s *adminService, username string, id int64, fn func(ctx context.Context, net *network) (T, error)) (T, error) {
	var zero T
	u, err := s.runningUser(ctx, username)
	if err != nil {
		return zero, err
	}
	v, err := callNetwork(ctx, s, u, id, fn)
	if errors.Is(err, errUserNotRunning) {
		return zero, errUserNotLoaded
	}
	return v, err
}

// callNetwork runs fn on u's goroutine with the network id, failing with
// adminapi.ErrNotFound if u has no such network. Unlike withNetwork, it
// returns errUserNotRunning and errUserBusy as they are, for callers that
// fall back to the database.
func callNetwork[T any](ctx context.Context, s *adminService, u *user, id int64, fn func(ctx context.Context, net *network) (T, error)) (T, error) {
	return adminCall(ctx, s, u, func(ctx context.Context, u *user) (T, error) {
		net := u.getNetworkByID(id)
		if net == nil {
			var zero T
			return zero, adminapi.ErrNotFound
		}
		return fn(ctx, net)
	})
}

func (s *adminService) ListChannels(ctx context.Context, username string, networkID int64) ([]adminapi.ChannelStatus, error) {
	if u := s.lookupUser(username); u != nil {
		l, err := callNetwork(ctx, s, u, networkID, func(ctx context.Context, net *network) ([]adminapi.ChannelStatus, error) {
			l := make([]adminapi.ChannelStatus, 0, net.channels.Len())
			net.channels.ForEach(func(_ string, ch *database.Channel) {
				l = append(l, liveChannelStatus(net, ch))
			})
			sortChannelStatuses(l)
			return l, nil
		})
		// A stopped or busy user can't report live state: use the DB
		if !errors.Is(err, errUserNotRunning) && !errors.Is(err, errUserBusy) {
			return l, err
		}
	}
	return s.dbChannels(ctx, username, networkID)
}

// dbChannels lists the saved channels of a network from the database.
func (s *adminService) dbChannels(ctx context.Context, username string, networkID int64) ([]adminapi.ChannelStatus, error) {
	record, err := s.getUserRecord(ctx, username)
	if err != nil {
		return nil, err
	}
	networks, err := s.srv.db.ListNetworks(ctx, record.ID)
	if err != nil {
		return nil, err
	}
	if !slices.ContainsFunc(networks, func(n database.Network) bool { return n.ID == networkID }) {
		return nil, adminapi.ErrNotFound
	}
	channels, err := s.srv.db.ListChannels(ctx, networkID)
	if err != nil {
		return nil, err
	}
	l := make([]adminapi.ChannelStatus, 0, len(channels))
	for i := range channels {
		l = append(l, adminapi.ChannelStatus{Channel: channelFromRecord(&channels[i])})
	}
	sortChannelStatuses(l)
	return l, nil
}

func (s *adminService) GetChannel(ctx context.Context, username string, networkID int64, name string) (*adminapi.ChannelStatus, error) {
	if u := s.lookupUser(username); u != nil {
		st, err := callNetwork(ctx, s, u, networkID, func(ctx context.Context, net *network) (*adminapi.ChannelStatus, error) {
			ch := net.channels.Get(name)
			if ch == nil {
				return nil, &channelNotFoundError{name}
			}
			st := liveChannelStatus(net, ch)
			return &st, nil
		})
		if !errors.Is(err, errUserNotRunning) && !errors.Is(err, errUserBusy) {
			return st, err
		}
	}

	l, err := s.dbChannels(ctx, username, networkID)
	if err != nil {
		return nil, err
	}
	// The network's casemapping is only known while connected
	nameCM := xirc.CaseMappingRFC1459(name)
	for i := range l {
		if xirc.CaseMappingRFC1459(l[i].Name) == nameCM {
			return &l[i], nil
		}
	}
	return nil, &channelNotFoundError{name}
}

func (s *adminService) CreateChannel(ctx context.Context, username string, networkID int64, name string, p adminapi.ChannelParams) (auditErr error) {
	defer func() { s.recordAudit(ctx, "channel.create", auditNetwork(username, networkID), auditErr) }()
	ch := &database.Channel{Name: name}
	if err := applyChannelParams(ch, p); err != nil {
		return err
	}
	if p.Detached != nil {
		ch.Detached = *p.Detached
	}

	_, err := withNetwork(ctx, s, username, networkID, func(ctx context.Context, net *network) (struct{}, error) {
		if err := validateChannelName(net, name); err != nil {
			return struct{}{}, err
		}
		if net.channels.Get(name) != nil {
			return struct{}{}, adminapi.InvalidError(fmt.Sprintf("channel %q already exists", name))
		}

		if err := s.srv.db.StoreChannel(ctx, net.ID, ch); err != nil {
			return struct{}{}, fmt.Errorf("failed to create channel: %w", err)
		}
		net.channels.Set(ch.Name, ch)

		if uc := net.conn; uc != nil && !uc.channels.Has(name) {
			params := []string{ch.Name}
			if ch.Key != "" {
				params = append(params, ch.Key)
			}
			uc.SendMessage(ctx, &irc.Message{Command: "JOIN", Params: params})
		}
		return struct{}{}, nil
	})
	return err
}

func (s *adminService) UpdateChannel(ctx context.Context, username string, networkID int64, name string, p adminapi.ChannelParams) (auditErr error) {
	defer func() { s.recordAudit(ctx, "channel.update", auditNetwork(username, networkID), auditErr) }()
	_, err := withNetwork(ctx, s, username, networkID, func(ctx context.Context, net *network) (struct{}, error) {
		ch := net.channels.Get(name)
		if ch == nil {
			return struct{}{}, &channelNotFoundError{name}
		}

		// Validate everything before changing live state
		updated := *ch
		if err := applyChannelParams(&updated, p); err != nil {
			return struct{}{}, err
		}
		ch.Key = updated.Key
		ch.RelayDetached = updated.RelayDetached
		ch.ReattachOn = updated.ReattachOn
		ch.DetachAfter = updated.DetachAfter
		ch.DetachOn = updated.DetachOn

		if p.Detached != nil && *p.Detached != ch.Detached {
			if *p.Detached {
				net.detach(ctx, ch)
			} else {
				net.attach(ctx, ch)
			}
		}

		if net.conn != nil {
			net.conn.updateChannelAutoDetach(ch.Name)
		}

		if err := s.srv.db.StoreChannel(ctx, net.ID, ch); err != nil {
			return struct{}{}, fmt.Errorf("failed to update channel: %w", err)
		}
		return struct{}{}, nil
	})
	return err
}

func (s *adminService) DeleteChannel(ctx context.Context, username string, networkID int64, name string) (auditErr error) {
	defer func() { s.recordAudit(ctx, "channel.delete", auditNetwork(username, networkID), auditErr) }()
	_, err := withNetwork(ctx, s, username, networkID, func(ctx context.Context, net *network) (struct{}, error) {
		ch := net.channels.Get(name)
		if ch == nil {
			return struct{}{}, &channelNotFoundError{name}
		}
		name := ch.Name
		if err := net.deleteChannel(ctx, name); err != nil {
			return struct{}{}, fmt.Errorf("failed to delete channel: %w", err)
		}
		if uc := net.conn; uc != nil && uc.channels.Has(name) {
			uc.SendMessage(ctx, &irc.Message{Command: "PART", Params: []string{name}})
		}
		return struct{}{}, nil
	})
	return err
}
