package bouncer

import (
	"context"
	"strings"
	"time"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/database"
	"github.com/klppl/nubbe/fileupload"
)

func (s *adminService) Uploads(ctx context.Context, username string) (adminapi.UploadUsage, error) {
	cfg := s.srv.Config()
	storage, ok := cfg.FileUploader.(fileupload.Manager)
	if !ok {
		return adminapi.UploadUsage{}, adminapi.ErrUploadsUnavailable
	}
	var user *database.User
	if username != "" {
		var err error
		user, err = s.getUserRecord(ctx, username)
		if err != nil {
			return adminapi.UploadUsage{}, err
		}
	}
	usage, err := storage.Usage(ctx, user)
	for i := range usage.Files {
		usage.Files[i].URL = strings.TrimRight(cfg.HTTPIngress, "/") + usage.Files[i].Path
	}
	return usage, err
}

func (s *adminService) DeleteUpload(ctx context.Context, username, id string) error {
	storage, ok := s.srv.Config().FileUploader.(fileupload.Manager)
	if !ok {
		return adminapi.ErrUploadsUnavailable
	}
	user, err := s.getUserRecord(ctx, username)
	if err != nil {
		return err
	}
	return storage.Delete(ctx, user, id)
}

func (s *Server) uploadExpiryLoop() {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		if storage, ok := s.Config().FileUploader.(fileupload.Manager); ok {
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			if err := storage.Prune(ctx, time.Now()); err != nil {
				s.Logger.Error("failed to expire uploads", "err", err)
			}
			cancel()
		}
		select {
		case <-s.stopCh:
			return
		case <-ticker.C:
		}
	}
}
