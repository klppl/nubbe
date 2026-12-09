package adminapi

import (
	"context"
	"time"
)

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

type HistoryService interface {
	// HistoryUsage applies the current expiry to the preview when proposedExpiry
	// is empty. A proposed duration of "0" previews disabling expiry.
	HistoryUsage(ctx context.Context, username, proposedExpiry string) (HistoryUsage, error)
}
