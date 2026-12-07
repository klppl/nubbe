package adminapi

import (
	"context"
	"time"
)

// Channel describes a saved channel of a network. Filter fields take one of
// "default", "none", "highlight" or "message".
type Channel struct {
	Name          string
	Key           string
	Detached      bool
	RelayDetached string
	ReattachOn    string
	DetachAfter   time.Duration
	DetachOn      string
}

// ChannelStatus combines a Channel with live upstream state.
type ChannelStatus struct {
	Channel
	Joined  bool
	Topic   string
	Members int
}

// ChannelParams holds optional fields for creating or partially updating a
// channel. Nil pointer fields are left unchanged on update or defaulted on
// create.
type ChannelParams struct {
	Key           *string
	Detached      *bool
	RelayDetached *string
	ReattachOn    *string
	DetachAfter   *time.Duration
	DetachOn      *string
}

// ChannelService manages the channels of a user's network (ZNC: per-network
// channel list with add/edit/delete, detach/attach).
type ChannelService interface {
	ListChannels(ctx context.Context, username string, networkID int64) ([]ChannelStatus, error)
	GetChannel(ctx context.Context, username string, networkID int64, name string) (*ChannelStatus, error)
	// CreateChannel saves the channel and joins it if the network is connected.
	CreateChannel(ctx context.Context, username string, networkID int64, name string, p ChannelParams) error
	UpdateChannel(ctx context.Context, username string, networkID int64, name string, p ChannelParams) error
	// DeleteChannel parts the channel and forgets it.
	DeleteChannel(ctx context.Context, username string, networkID int64, name string) error
}
