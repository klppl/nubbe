package bouncer

import (
	"context"
	"database/sql"
	"errors"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/database"
	"github.com/klppl/nubbe/internal/certfp"
)

// Client certificate import and staged rotation. The pending certificate is
// kept in the database only: it isn't used to connect until activated.

func certInfo(cert []byte) *adminapi.CertInfo {
	if len(cert) == 0 {
		return nil
	}
	info, err := certfp.Info(cert)
	if err != nil {
		// Still show the fingerprints of an unparsable certificate.
		return &adminapi.CertInfo{CertFingerprints: certfp.Fingerprints(cert)}
	}
	return info
}

func pendingCertError(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return adminapi.ErrNotFound
	}
	return err
}

func (s *adminService) NetworkCerts(ctx context.Context, username string, networkID int64) (*adminapi.NetworkCerts, error) {
	return networkAuthCall(ctx, s, username, networkID, false, func(record *database.Network) (*adminapi.NetworkCerts, error) {
		pending, _, err := s.srv.db.GetPendingNetworkCert(ctx, record.ID)
		if err != nil {
			return nil, pendingCertError(err)
		}
		certs := &adminapi.NetworkCerts{Pending: certInfo(pending)}
		if record.SASL.Mechanism == "EXTERNAL" {
			certs.Active = certInfo(record.SASL.External.CertBlob)
		}
		return certs, nil
	})
}

// setActiveCert enables SASL EXTERNAL with cert and key, returning the
// previous EXTERNAL certificate and key, if any.
func (s *adminService) setActiveCert(ctx context.Context, username string, networkID int64, cert, key []byte) (oldCert, oldKey []byte, err error) {
	type old struct{ cert, key []byte }
	o, err := networkAuthCall(ctx, s, username, networkID, true, func(record *database.Network) (old, error) {
		var o old
		if record.SASL.Mechanism == "EXTERNAL" {
			o = old{record.SASL.External.CertBlob, record.SASL.External.PrivKeyBlob}
		}
		record.SASL = database.SASL{Mechanism: "EXTERNAL"}
		record.SASL.External.CertBlob = cert
		record.SASL.External.PrivKeyBlob = key
		return o, nil
	})
	return o.cert, o.key, err
}

func (s *adminService) storePending(ctx context.Context, username string, networkID int64, cert, key []byte) error {
	// Resolve the network through the user first, so that a user can't
	// reach another user's network ID.
	_, err := networkAuthCall(ctx, s, username, networkID, false, func(record *database.Network) (struct{}, error) {
		return struct{}{}, pendingCertError(s.srv.db.StorePendingNetworkCert(ctx, record.ID, cert, key))
	})
	return err
}

func (s *adminService) ImportNetworkCert(ctx context.Context, username string, networkID int64, pem []byte, pending bool) (_ *adminapi.CertInfo, auditErr error) {
	defer func() {
		action := "credentials.network-certificate.import"
		if pending {
			action += "-pending"
		}
		s.recordAudit(ctx, action, auditNetwork(username, networkID), auditErr)
	}()
	if len(pem) > adminapi.MaxCertPEMBytes {
		return nil, adminapi.InvalidError("the PEM data is too large")
	}
	key, cert, err := certfp.ParsePEM(pem)
	if err != nil {
		return nil, err
	}
	if pending {
		err = s.storePending(ctx, username, networkID, cert, key)
	} else {
		_, _, err = s.setActiveCert(ctx, username, networkID, cert, key)
	}
	if err != nil {
		return nil, err
	}
	return certInfo(cert), nil
}

func (s *adminService) StageNetworkCert(ctx context.Context, username string, networkID int64, keyType string, bits int) (_ *adminapi.CertInfo, auditErr error) {
	defer func() {
		s.recordAudit(ctx, "credentials.network-certificate.stage", auditNetwork(username, networkID), auditErr)
	}()
	// Check the network before the (slow) key generation.
	if _, err := s.NetworkCerts(ctx, username, networkID); err != nil {
		return nil, err
	}
	key, cert, err := certfp.Generate(keyType, bits)
	if err != nil {
		return nil, err
	}
	if err := s.storePending(ctx, username, networkID, cert, key); err != nil {
		return nil, err
	}
	return certInfo(cert), nil
}

func (s *adminService) ActivateNetworkCert(ctx context.Context, username string, networkID int64) (_ *adminapi.NetworkCerts, auditErr error) {
	defer func() {
		s.recordAudit(ctx, "credentials.network-certificate.activate", auditNetwork(username, networkID), auditErr)
	}()
	var cert, key []byte
	_, err := networkAuthCall(ctx, s, username, networkID, false, func(record *database.Network) (struct{}, error) {
		var err error
		cert, key, err = s.srv.db.GetPendingNetworkCert(ctx, record.ID)
		return struct{}{}, pendingCertError(err)
	})
	if err != nil {
		return nil, err
	}
	if len(cert) == 0 || len(key) == 0 {
		return nil, adminapi.InvalidError("no pending certificate: stage or import one first")
	}
	oldCert, oldKey, err := s.setActiveCert(ctx, username, networkID, cert, key)
	if err != nil {
		return nil, err
	}
	// Keep the previous certificate staged, for a rollback.
	if err := s.storePending(ctx, username, networkID, oldCert, oldKey); err != nil {
		return nil, err
	}
	return &adminapi.NetworkCerts{Active: certInfo(cert), Pending: certInfo(oldCert)}, nil
}

func (s *adminService) DiscardPendingNetworkCert(ctx context.Context, username string, networkID int64) (auditErr error) {
	defer func() {
		s.recordAudit(ctx, "credentials.network-certificate.discard", auditNetwork(username, networkID), auditErr)
	}()
	return s.storePending(ctx, username, networkID, nil, nil)
}
