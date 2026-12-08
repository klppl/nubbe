package adminapi

import (
	"context"
	"time"
)

var ErrUploadsUnavailable = InvalidError("filesystem uploads are unavailable")

type Upload struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	URL       string    `json:"url,omitempty"`
	Path      string    `json:"path"`
	Bytes     int64     `json:"bytes"`
	UpdatedAt time.Time `json:"updated_at"`
}

type UploadUsage struct {
	Bytes      int64    `json:"bytes"`
	QuotaBytes int64    `json:"quota_bytes"`
	Count      int      `json:"count"`
	Files      []Upload `json:"files,omitempty"`
}

type UploadService interface {
	// Uploads returns global usage for an empty username.
	Uploads(ctx context.Context, username string) (UploadUsage, error)
	DeleteUpload(ctx context.Context, username, id string) error
}
