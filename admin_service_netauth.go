package nubbe

import (
	"context"

	"github.com/klppl/nubbe/adminapi"
)

// TODO: stubs from the shared contract; replaced by the netauth implementation.

func (s *adminService) GetNetworkSASL(ctx context.Context, username string, networkID int64) (*adminapi.SASLStatus, error) {
	return nil, adminapi.ErrNotImplemented
}

func (s *adminService) SetNetworkSASLPlain(ctx context.Context, username string, networkID int64, saslUser, saslPass string) error {
	return adminapi.ErrNotImplemented
}

func (s *adminService) ResetNetworkSASL(ctx context.Context, username string, networkID int64) error {
	return adminapi.ErrNotImplemented
}

func (s *adminService) GenerateNetworkCert(ctx context.Context, username string, networkID int64, keyType string, bits int) (*adminapi.CertFingerprints, error) {
	return nil, adminapi.ErrNotImplemented
}

func (s *adminService) NetworkCertFingerprints(ctx context.Context, username string, networkID int64) (*adminapi.CertFingerprints, error) {
	return nil, adminapi.ErrNotImplemented
}

func (s *adminService) ReconnectNetwork(ctx context.Context, username string, networkID int64) error {
	return adminapi.ErrNotImplemented
}

func (s *adminService) ListDeviceCertificates(ctx context.Context, username string) ([]adminapi.DeviceCertificate, error) {
	return nil, adminapi.ErrNotImplemented
}

func (s *adminService) DeleteDeviceCertificate(ctx context.Context, username string, id int64) error {
	return adminapi.ErrNotImplemented
}
