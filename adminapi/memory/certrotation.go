package memory

import (
	"context"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/internal/certfp"
)

func memoryCertInfo(cert []byte) *adminapi.CertInfo {
	if len(cert) == 0 {
		return nil
	}
	info, err := certfp.Info(cert)
	if err != nil {
		return &adminapi.CertInfo{CertFingerprints: certfp.Fingerprints(cert)}
	}
	return info
}

func (s *Service) NetworkCerts(ctx context.Context, username string, networkID int64) (*adminapi.NetworkCerts, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	u, err := s.netAuthEntry(ctx, username, networkID)
	if err != nil {
		return nil, err
	}
	certs := &adminapi.NetworkCerts{Pending: memoryCertInfo(s.pendingCerts[networkID])}
	if auth := u.auth[networkID]; auth.status.Mechanism == "EXTERNAL" {
		if cert := s.activeCerts[networkID]; cert != nil {
			certs.Active = memoryCertInfo(cert)
		} else if auth.status.HasCert {
			certs.Active = &adminapi.CertInfo{CertFingerprints: auth.fingerprints}
		}
	}
	return certs, nil
}

func (s *Service) setCert(ctx context.Context, username string, networkID int64, cert []byte, pending bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, err := s.netAuthEntry(ctx, username, networkID)
	if err != nil {
		return err
	}
	if s.activeCerts == nil {
		s.activeCerts, s.pendingCerts = make(map[int64][]byte), make(map[int64][]byte)
	}
	if pending {
		s.pendingCerts[networkID] = cert
		return nil
	}
	s.activeCerts[networkID] = cert
	if u.auth == nil {
		u.auth = make(map[int64]networkAuth)
	}
	u.auth[networkID] = networkAuth{
		status:       adminapi.SASLStatus{Mechanism: "EXTERNAL", HasCert: true},
		fingerprints: certfp.Fingerprints(cert),
	}
	return nil
}

func (s *Service) ImportNetworkCert(ctx context.Context, username string, networkID int64, pem []byte, pending bool) (*adminapi.CertInfo, error) {
	if len(pem) > adminapi.MaxCertPEMBytes {
		return nil, adminapi.InvalidError("the PEM data is too large")
	}
	_, cert, err := certfp.ParsePEM(pem)
	if err != nil {
		return nil, err
	}
	if err := s.setCert(ctx, username, networkID, cert, pending); err != nil {
		return nil, err
	}
	return memoryCertInfo(cert), nil
}

func (s *Service) StageNetworkCert(ctx context.Context, username string, networkID int64, keyType string, bits int) (*adminapi.CertInfo, error) {
	_, cert, err := certfp.Generate(keyType, bits)
	if err != nil {
		return nil, err
	}
	if err := s.setCert(ctx, username, networkID, cert, true); err != nil {
		return nil, err
	}
	return memoryCertInfo(cert), nil
}

func (s *Service) ActivateNetworkCert(ctx context.Context, username string, networkID int64) (*adminapi.NetworkCerts, error) {
	s.mu.RLock()
	pending, old := s.pendingCerts[networkID], s.activeCerts[networkID]
	s.mu.RUnlock()
	if _, err := s.NetworkCerts(ctx, username, networkID); err != nil {
		return nil, err
	}
	if pending == nil {
		return nil, adminapi.InvalidError("no pending certificate: stage or import one first")
	}
	if err := s.setCert(ctx, username, networkID, pending, false); err != nil {
		return nil, err
	}
	if err := s.setCert(ctx, username, networkID, old, true); err != nil {
		return nil, err
	}
	return &adminapi.NetworkCerts{Active: memoryCertInfo(pending), Pending: memoryCertInfo(old)}, nil
}

func (s *Service) DiscardPendingNetworkCert(ctx context.Context, username string, networkID int64) error {
	return s.setCert(ctx, username, networkID, nil, true)
}
