package httpapi

import (
	"context"
	"fmt"
	"net/http"
	"net/url"

	"github.com/klppl/nubbe/adminapi"
)

func networkAuthPath(username string, id int64, resource string) string {
	return fmt.Sprintf("/v1/users/%s/networks/%d/%s", url.PathEscape(username), id, resource)
}

func (c *Client) GetNetworkSASL(ctx context.Context, username string, networkID int64) (*adminapi.SASLStatus, error) {
	var status SASLStatus
	if err := c.do(ctx, http.MethodGet, networkAuthPath(username, networkID, "sasl"), nil, &status); err != nil {
		return nil, err
	}
	return (*adminapi.SASLStatus)(&status), nil
}

func (c *Client) SetNetworkSASLPlain(ctx context.Context, username string, networkID int64, saslUser, saslPass string) error {
	req := SetSASLPlainRequest{Username: &saslUser, Password: &saslPass}
	return c.do(ctx, http.MethodPut, networkAuthPath(username, networkID, "sasl"), req, nil)
}

func (c *Client) SetNetworkSASLPassword(ctx context.Context, username string, networkID int64, mechanism, saslUser, saslPass string) error {
	req := SetSASLPlainRequest{Mechanism: mechanism, Username: &saslUser, Password: &saslPass}
	return c.do(ctx, http.MethodPut, networkAuthPath(username, networkID, "sasl"), req, nil)
}

func (c *Client) ResetNetworkSASL(ctx context.Context, username string, networkID int64) error {
	return c.do(ctx, http.MethodDelete, networkAuthPath(username, networkID, "sasl"), nil, nil)
}

func (c *Client) GenerateNetworkCert(ctx context.Context, username string, networkID int64, keyType string, bits int) (*adminapi.CertFingerprints, error) {
	var fp CertFingerprints
	req := GenerateCertRequest{KeyType: keyType, Bits: bits}
	if err := c.do(ctx, http.MethodPost, networkAuthPath(username, networkID, "cert"), req, &fp); err != nil {
		return nil, err
	}
	return (*adminapi.CertFingerprints)(&fp), nil
}

func (c *Client) NetworkCertFingerprints(ctx context.Context, username string, networkID int64) (*adminapi.CertFingerprints, error) {
	var fp CertFingerprints
	if err := c.do(ctx, http.MethodGet, networkAuthPath(username, networkID, "cert"), nil, &fp); err != nil {
		return nil, err
	}
	return (*adminapi.CertFingerprints)(&fp), nil
}

func (c *Client) ReconnectNetwork(ctx context.Context, username string, networkID int64) error {
	return c.do(ctx, http.MethodPost, networkAuthPath(username, networkID, "reconnect"), nil, nil)
}

func (c *Client) ListDeviceCertificates(ctx context.Context, username string) ([]adminapi.DeviceCertificate, error) {
	var certs []DeviceCertificate
	path := "/v1/users/" + url.PathEscape(username) + "/device-certificates"
	if err := c.do(ctx, http.MethodGet, path, nil, &certs); err != nil {
		return nil, err
	}
	out := make([]adminapi.DeviceCertificate, len(certs))
	for i, cert := range certs {
		out[i] = adminapi.DeviceCertificate(cert)
	}
	return out, nil
}

func (c *Client) DeleteDeviceCertificate(ctx context.Context, username string, id int64) error {
	path := fmt.Sprintf("/v1/users/%s/device-certificates/%d", url.PathEscape(username), id)
	return c.do(ctx, http.MethodDelete, path, nil, nil)
}
