package memory

import (
	"context"
	"slices"
	"time"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/internal/certfp"
)

type networkAuth struct {
	status       adminapi.SASLStatus
	fingerprints adminapi.CertFingerprints
}

func (s *Service) netAuthEntry(ctx context.Context, username string, id int64) (*userEntry, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	u := s.users[username]
	if u == nil || u.networks[id] == nil {
		return nil, adminapi.ErrNotFound
	}
	return u, nil
}

func (s *Service) GetNetworkSASL(ctx context.Context, username string, networkID int64) (*adminapi.SASLStatus, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	u, err := s.netAuthEntry(ctx, username, networkID)
	if err != nil {
		return nil, err
	}
	status := u.auth[networkID].status
	return &status, nil
}

func (s *Service) setNetAuth(ctx context.Context, username string, networkID int64, auth networkAuth) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, err := s.netAuthEntry(ctx, username, networkID)
	if err != nil {
		return err
	}
	if u.auth == nil {
		u.auth = make(map[int64]networkAuth)
	}
	u.auth[networkID] = auth
	return nil
}

func (s *Service) SetNetworkSASLPlain(ctx context.Context, username string, networkID int64, saslUser, saslPass string) error {
	return s.SetNetworkSASLPassword(ctx, username, networkID, "PLAIN", saslUser, saslPass)
}

func (s *Service) SetNetworkSASLPassword(ctx context.Context, username string, networkID int64, mechanism, saslUser, _ string) error {
	if !adminapi.IsSASLPasswordMechanism(mechanism) {
		return adminapi.InvalidError("unsupported SASL mechanism")
	}
	return s.setNetAuth(ctx, username, networkID, networkAuth{status: adminapi.SASLStatus{Mechanism: mechanism, PlainUsername: saslUser}})
}

func (s *Service) ResetNetworkSASL(ctx context.Context, username string, networkID int64) error {
	return s.setNetAuth(ctx, username, networkID, networkAuth{})
}

func (s *Service) GenerateNetworkCert(ctx context.Context, username string, networkID int64, keyType string, bits int) (*adminapi.CertFingerprints, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	_, cert, err := certfp.Generate(keyType, bits)
	if err != nil {
		return nil, err
	}
	fp := certfp.Fingerprints(cert)
	err = s.setNetAuth(ctx, username, networkID, networkAuth{
		status:       adminapi.SASLStatus{Mechanism: "EXTERNAL", HasCert: true},
		fingerprints: fp,
	})
	if err != nil {
		return nil, err
	}
	return &fp, nil
}

func (s *Service) NetworkCertFingerprints(ctx context.Context, username string, networkID int64) (*adminapi.CertFingerprints, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	u, err := s.netAuthEntry(ctx, username, networkID)
	if err != nil {
		return nil, err
	}
	auth := u.auth[networkID]
	if !auth.status.HasCert {
		return nil, adminapi.ErrNotFound
	}
	return &auth.fingerprints, nil
}

func (s *Service) ReconnectNetwork(ctx context.Context, username string, networkID int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, err := s.netAuthEntry(ctx, username, networkID)
	if err != nil {
		return err
	}
	net := u.networks[networkID]
	if !u.user.Enabled || !net.Enabled {
		return adminapi.InvalidError("network is disabled")
	}
	net.State = adminapi.Disconnected
	net.LastError = ""
	net.Channels = 0
	net.ConnectedSince = time.Time{}
	return nil
}

// SetDeviceCertificates seeds certificate metadata for previews and tests.
func (s *Service) SetDeviceCertificates(username string, certs []adminapi.DeviceCertificate) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	u := s.users[username]
	if u == nil {
		return adminapi.ErrNotFound
	}
	u.devices = slices.Clone(certs)
	return nil
}

func (s *Service) ListDeviceCertificates(ctx context.Context, username string) ([]adminapi.DeviceCertificate, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	u := s.users[username]
	if u == nil {
		return nil, adminapi.ErrNotFound
	}
	return append([]adminapi.DeviceCertificate{}, u.devices...), nil
}

func (s *Service) DeleteDeviceCertificate(ctx context.Context, username string, id int64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	u := s.users[username]
	if u == nil {
		return adminapi.ErrNotFound
	}
	for i, cert := range u.devices {
		if cert.ID == id {
			u.devices = slices.Delete(u.devices, i, i+1)
			return nil
		}
	}
	return adminapi.ErrNotFound
}
