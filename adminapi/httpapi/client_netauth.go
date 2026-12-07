package httpapi

import (
	"context"

	"github.com/klppl/nubbe/adminapi"
)

// TODO: stubs from the shared contract; replaced by the netauth implementation.

func (c *Client) GetNetworkSASL(ctx context.Context, username string, networkID int64) (*adminapi.SASLStatus, error) {
	return nil, adminapi.ErrNotImplemented
}

func (c *Client) SetNetworkSASLPlain(ctx context.Context, username string, networkID int64, saslUser, saslPass string) error {
	return adminapi.ErrNotImplemented
}

func (c *Client) ResetNetworkSASL(ctx context.Context, username string, networkID int64) error {
	return adminapi.ErrNotImplemented
}

func (c *Client) GenerateNetworkCert(ctx context.Context, username string, networkID int64, keyType string, bits int) (*adminapi.CertFingerprints, error) {
	return nil, adminapi.ErrNotImplemented
}

func (c *Client) NetworkCertFingerprints(ctx context.Context, username string, networkID int64) (*adminapi.CertFingerprints, error) {
	return nil, adminapi.ErrNotImplemented
}

func (c *Client) ReconnectNetwork(ctx context.Context, username string, networkID int64) error {
	return adminapi.ErrNotImplemented
}

func (c *Client) ListDeviceCertificates(ctx context.Context, username string) ([]adminapi.DeviceCertificate, error) {
	return nil, adminapi.ErrNotImplemented
}

func (c *Client) DeleteDeviceCertificate(ctx context.Context, username string, id int64) error {
	return adminapi.ErrNotImplemented
}
