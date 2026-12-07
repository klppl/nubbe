package memory

import (
	"context"

	"github.com/klppl/nubbe/adminapi"
)

// TODO: stubs from the shared contract; replaced by the netauth implementation.

func (s *Service) GetNetworkSASL(ctx context.Context, username string, networkID int64) (*adminapi.SASLStatus, error) {
	return nil, adminapi.ErrNotImplemented
}

func (s *Service) SetNetworkSASLPlain(ctx context.Context, username string, networkID int64, saslUser, saslPass string) error {
	return adminapi.ErrNotImplemented
}

func (s *Service) ResetNetworkSASL(ctx context.Context, username string, networkID int64) error {
	return adminapi.ErrNotImplemented
}

func (s *Service) GenerateNetworkCert(ctx context.Context, username string, networkID int64, keyType string, bits int) (*adminapi.CertFingerprints, error) {
	return nil, adminapi.ErrNotImplemented
}

func (s *Service) NetworkCertFingerprints(ctx context.Context, username string, networkID int64) (*adminapi.CertFingerprints, error) {
	return nil, adminapi.ErrNotImplemented
}

func (s *Service) ReconnectNetwork(ctx context.Context, username string, networkID int64) error {
	return adminapi.ErrNotImplemented
}

func (s *Service) ListDeviceCertificates(ctx context.Context, username string) ([]adminapi.DeviceCertificate, error) {
	return nil, adminapi.ErrNotImplemented
}

func (s *Service) DeleteDeviceCertificate(ctx context.Context, username string, id int64) error {
	return adminapi.ErrNotImplemented
}
