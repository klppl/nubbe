package adminapi

import (
	"context"
	"time"
)

// CertInfo describes a client certificate without its key.
type CertInfo struct {
	CertFingerprints
	Subject  string    `json:"subject"`
	NotAfter time.Time `json:"not_after"`
}

// NetworkCerts lists a network's active SASL EXTERNAL certificate and the
// staged one waiting to replace it. Either may be nil.
type NetworkCerts struct {
	Active  *CertInfo `json:"active,omitempty"`
	Pending *CertInfo `json:"pending,omitempty"`
}

// MaxCertPEMBytes caps an imported PEM bundle.
const MaxCertPEMBytes = 64 << 10

// CertRotationService imports client certificates and rotates them in two
// steps: stage a new certificate, register its fingerprint with the
// network's services (NickServ CERT ADD) while the old one still logs in,
// then activate it.
type CertRotationService interface {
	NetworkCerts(ctx context.Context, username string, networkID int64) (*NetworkCerts, error)
	// ImportNetworkCert reads a PEM certificate and its unencrypted private
	// key. With pending, it is staged; otherwise it becomes active right
	// away and SASL EXTERNAL is enabled.
	ImportNetworkCert(ctx context.Context, username string, networkID int64, pem []byte, pending bool) (*CertInfo, error)
	// StageNetworkCert generates a pending certificate, like
	// GenerateNetworkCert.
	StageNetworkCert(ctx context.Context, username string, networkID int64, keyType string, bits int) (*CertInfo, error)
	// ActivateNetworkCert swaps the pending and active certificates and
	// enables SASL EXTERNAL. The previous certificate stays pending, so
	// activating again rolls back. It takes effect on the next connection.
	ActivateNetworkCert(ctx context.Context, username string, networkID int64) (*NetworkCerts, error)
	DiscardPendingNetworkCert(ctx context.Context, username string, networkID int64) error
}
