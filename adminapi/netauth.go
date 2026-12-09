package adminapi

import (
	"context"
	"slices"
	"time"
)

// SASLStatus describes a network's upstream SASL configuration. Secrets are
// never returned.
type SASLStatus struct {
	Mechanism     string // "", "PLAIN", "SCRAM-SHA-256", "SCRAM-SHA-512" or "EXTERNAL"
	PlainUsername string // the SASL username, for PLAIN and SCRAM
	HasCert       bool   // an EXTERNAL client certificate is stored
}

// SASLPasswordMechanisms lists the SASL mechanisms that use a username and
// password, as accepted by SetNetworkSASLPassword.
var SASLPasswordMechanisms = []string{"PLAIN", "SCRAM-SHA-256", "SCRAM-SHA-512"}

// IsSASLPasswordMechanism reports whether mech is in SASLPasswordMechanisms.
func IsSASLPasswordMechanism(mech string) bool {
	return slices.Contains(SASLPasswordMechanisms, mech)
}

// CertFingerprints holds the fingerprints of a network's stored client
// certificate, hex-encoded.
type CertFingerprints struct {
	SHA1   string `json:"sha1"`
	SHA256 string `json:"sha256"`
	SHA512 string `json:"sha512"`
}

// DeviceCertificate is a client certificate a user registered to log in to
// the bouncer.
type DeviceCertificate struct {
	ID          int64
	Label       string
	Fingerprint string // hex-encoded SHA-512
	LastUsed    time.Time
	LastIP      string
}

// NetworkAuthService manages upstream authentication, network actions and
// a user's device certificates (ZNC: sasl/cert modules, "jump").
type NetworkAuthService interface {
	GetNetworkSASL(ctx context.Context, username string, networkID int64) (*SASLStatus, error)
	SetNetworkSASLPlain(ctx context.Context, username string, networkID int64, saslUser, saslPass string) error
	// SetNetworkSASLPassword stores a SASL username and password for
	// mechanism: "PLAIN", "SCRAM-SHA-256" or "SCRAM-SHA-512".
	SetNetworkSASLPassword(ctx context.Context, username string, networkID int64, mechanism, saslUser, saslPass string) error
	ResetNetworkSASL(ctx context.Context, username string, networkID int64) error
	// GenerateNetworkCert creates a new client certificate for SASL EXTERNAL.
	// keyType is "rsa" (the default), "ecdsa" or "ed25519".
	// bits applies to RSA only (0 uses the default).
	GenerateNetworkCert(ctx context.Context, username string, networkID int64, keyType string, bits int) (*CertFingerprints, error)
	NetworkCertFingerprints(ctx context.Context, username string, networkID int64) (*CertFingerprints, error)
	// ReconnectNetwork drops and re-establishes the upstream connection.
	ReconnectNetwork(ctx context.Context, username string, networkID int64) error

	ListDeviceCertificates(ctx context.Context, username string) ([]DeviceCertificate, error)
	DeleteDeviceCertificate(ctx context.Context, username string, id int64) error
}
