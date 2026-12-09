package bouncer

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/database"
	"github.com/klppl/nubbe/internal/certfp"
)

func networkAuthCall[T any](ctx context.Context, s *adminService, username string, id int64, write bool, fn func(*database.Network) (T, error)) (T, error) {
	var zero T
	run := func(ctx context.Context, userID int64, record *database.Network) (T, error) {
		result, err := fn(record)
		if err != nil {
			return zero, err
		}
		if write {
			if err := s.srv.db.StoreNetwork(ctx, userID, record); err != nil {
				return zero, err
			}
		}
		return result, nil
	}
	if u := s.lookupUser(username); u != nil {
		result, err := adminCall(ctx, s, u, func(ctx context.Context, u *user) (T, error) {
			net := u.getNetworkByID(id)
			if net == nil {
				return zero, adminapi.ErrNotFound
			}
			record := net.Network
			result, err := run(ctx, u.ID, &record)
			if write && err == nil {
				net.SASL = record.SASL
			}
			return result, err
		})
		if !errors.Is(err, errUserNotRunning) && (write || !errors.Is(err, errUserBusy)) {
			return result, err
		}
	}
	u, err := s.getUserRecord(ctx, username)
	if err != nil {
		return zero, err
	}
	records, err := s.srv.db.ListNetworks(ctx, u.ID)
	if err != nil {
		return zero, err
	}
	for _, record := range records {
		if record.ID == id {
			return run(ctx, u.ID, &record)
		}
	}
	return zero, adminapi.ErrNotFound
}

func (s *adminService) GetNetworkSASL(ctx context.Context, username string, networkID int64) (*adminapi.SASLStatus, error) {
	return networkAuthCall(ctx, s, username, networkID, false, func(record *database.Network) (*adminapi.SASLStatus, error) {
		status := &adminapi.SASLStatus{Mechanism: record.SASL.Mechanism, HasCert: len(record.SASL.External.CertBlob) > 0}
		if adminapi.IsSASLPasswordMechanism(status.Mechanism) {
			status.PlainUsername = record.SASL.Plain.Username
		}
		return status, nil
	})
}

func (s *adminService) SetNetworkSASLPlain(ctx context.Context, username string, networkID int64, saslUser, saslPass string) error {
	return s.SetNetworkSASLPassword(ctx, username, networkID, "PLAIN", saslUser, saslPass)
}

func (s *adminService) SetNetworkSASLPassword(ctx context.Context, username string, networkID int64, mechanism, saslUser, saslPass string) (auditErr error) {
	defer func() {
		s.recordAudit(ctx, "credentials.network-sasl.set", auditNetwork(username, networkID), auditErr)
	}()
	if !adminapi.IsSASLPasswordMechanism(mechanism) {
		return adminapi.InvalidError(fmt.Sprintf("unsupported SASL mechanism %q (want one of %s)", mechanism, strings.Join(adminapi.SASLPasswordMechanisms, ", ")))
	}
	_, err := networkAuthCall(ctx, s, username, networkID, true, func(record *database.Network) (struct{}, error) {
		record.SASL = database.SASL{Mechanism: mechanism}
		record.SASL.Plain.Username = saslUser
		record.SASL.Plain.Password = saslPass
		return struct{}{}, nil
	})
	return err
}

func (s *adminService) ResetNetworkSASL(ctx context.Context, username string, networkID int64) (auditErr error) {
	defer func() {
		s.recordAudit(ctx, "credentials.network-sasl.reset", auditNetwork(username, networkID), auditErr)
	}()
	_, err := networkAuthCall(ctx, s, username, networkID, true, func(record *database.Network) (struct{}, error) {
		record.SASL = database.SASL{}
		return struct{}{}, nil
	})
	return err
}

func (s *adminService) GenerateNetworkCert(ctx context.Context, username string, networkID int64, keyType string, bits int) (_ *adminapi.CertFingerprints, auditErr error) {
	defer func() {
		s.recordAudit(ctx, "credentials.network-certificate.generate", auditNetwork(username, networkID), auditErr)
	}()
	key, cert, err := certfp.Generate(keyType, bits)
	if err != nil {
		return nil, err
	}
	fingerprints := certfp.Fingerprints(cert)
	return networkAuthCall(ctx, s, username, networkID, true, func(record *database.Network) (*adminapi.CertFingerprints, error) {
		record.SASL = database.SASL{Mechanism: "EXTERNAL"}
		record.SASL.External.CertBlob = cert
		record.SASL.External.PrivKeyBlob = key
		return &fingerprints, nil
	})
}

func (s *adminService) NetworkCertFingerprints(ctx context.Context, username string, networkID int64) (*adminapi.CertFingerprints, error) {
	return networkAuthCall(ctx, s, username, networkID, false, func(record *database.Network) (*adminapi.CertFingerprints, error) {
		if record.SASL.Mechanism != "EXTERNAL" || len(record.SASL.External.CertBlob) == 0 {
			return nil, adminapi.ErrNotFound
		}
		fingerprints := certfp.Fingerprints(record.SASL.External.CertBlob)
		return &fingerprints, nil
	})
}

func (s *adminService) ReconnectNetwork(ctx context.Context, username string, networkID int64) error {
	u, err := s.runningUser(ctx, username)
	if err != nil {
		return err
	}
	_, err = adminCall(ctx, s, u, func(ctx context.Context, u *user) (struct{}, error) {
		net := u.getNetworkByID(networkID)
		if net == nil {
			return struct{}{}, adminapi.ErrNotFound
		}
		if !u.Enabled || !net.Enabled {
			return struct{}{}, adminapi.InvalidError("network is disabled")
		}
		record := net.Network
		u.replaceNetwork(ctx, net, &record)
		return struct{}{}, nil
	})
	if errors.Is(err, errUserNotRunning) {
		return errUserNotLoaded
	}
	return err
}

func (s *adminService) ListDeviceCertificates(ctx context.Context, username string) ([]adminapi.DeviceCertificate, error) {
	u, err := s.getUserRecord(ctx, username)
	if err != nil {
		return nil, err
	}
	certs, err := s.srv.db.ListDeviceCertificates(ctx, u.ID)
	if err != nil {
		return nil, err
	}
	out := make([]adminapi.DeviceCertificate, 0, len(certs))
	for _, cert := range certs {
		out = append(out, adminapi.DeviceCertificate{ID: cert.ID, Label: cert.Label, Fingerprint: hex.EncodeToString(cert.Fingerprint), LastUsed: cert.LastUsed, LastIP: cert.LastIP})
	}
	return out, nil
}

func (s *adminService) DeleteDeviceCertificate(ctx context.Context, username string, id int64) (auditErr error) {
	defer func() { s.recordAudit(ctx, "credentials.device-certificate.delete", username, auditErr) }()
	if u := s.lookupUser(username); u != nil {
		// Serialize the ID lookup and deletion with BouncerServ registration.
		_, err := adminCall(ctx, s, u, func(ctx context.Context, u *user) (struct{}, error) {
			return struct{}{}, s.deleteDeviceCertificate(ctx, u.ID, id)
		})
		if !errors.Is(err, errUserNotRunning) {
			return err
		}
	}
	u, err := s.getUserRecord(ctx, username)
	if err != nil {
		return err
	}
	return s.deleteDeviceCertificate(ctx, u.ID, id)
}

func (s *adminService) deleteDeviceCertificate(ctx context.Context, userID, id int64) error {
	certs, err := s.srv.db.ListDeviceCertificates(ctx, userID)
	if err != nil {
		return err
	}
	for _, cert := range certs {
		if cert.ID == id {
			return s.srv.db.DeleteDeviceCertificate(ctx, userID, cert.Fingerprint)
		}
	}
	return adminapi.ErrNotFound
}
