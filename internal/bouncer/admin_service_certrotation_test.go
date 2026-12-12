package bouncer

import (
	"bytes"
	"encoding/pem"
	"strings"
	"testing"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/internal/certfp"
	"github.com/klppl/nubbe/msgstore"
)

func TestCertRotation(t *testing.T) {
	srv, network, _ := startChatHistoryServer(t, msgstore.DriverDB, "")
	svc := srv.AdminService()
	ctx := t.Context()
	activeCert := func() []byte {
		t.Helper()
		u, err := srv.db.GetUser(ctx, testUsername)
		if err != nil {
			t.Fatal(err)
		}
		nets, err := srv.db.ListNetworks(ctx, u.ID)
		if err != nil || len(nets) != 1 {
			t.Fatalf("ListNetworks = %v, %v", nets, err)
		}
		if nets[0].SASL.Mechanism != "EXTERNAL" {
			return nil
		}
		return nets[0].SASL.External.CertBlob
	}

	// Import an existing identity and use it right away.
	key, cert, err := certfp.Generate("ed25519", 0)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	pem.Encode(&buf, &pem.Block{Type: "CERTIFICATE", Bytes: cert})
	pem.Encode(&buf, &pem.Block{Type: "PRIVATE KEY", Bytes: key})
	info, err := svc.ImportNetworkCert(ctx, testUsername, network.ID, buf.Bytes(), false)
	if err != nil || info.SHA512 != certfp.Fingerprints(cert).SHA512 || !bytes.Equal(activeCert(), cert) {
		t.Fatalf("import = %+v, %v", info, err)
	}
	if _, err := svc.ImportNetworkCert(ctx, testUsername, network.ID, []byte("nope"), true); !strings.Contains(errString(err), "invalid certificate") {
		t.Fatalf("bad PEM: %v", err)
	}
	if _, err := svc.ActivateNetworkCert(ctx, testUsername, network.ID); err == nil {
		t.Fatalf("activate without a pending certificate succeeded")
	}

	// Stage a new one through BouncerServ: the old one stays active.
	dc := createTestDownstream(t, srv)
	defer dc.Close()
	registerDownstreamConnCaps(t, dc, network)
	replies := serviceReplies(t, dc, "certfp stage -key-type ecdsa")
	if len(replies) != 2 || !strings.HasPrefix(replies[0], "Pending certificate generated: SHA-256 ") || !strings.Contains(replies[1], "CERT ADD") {
		t.Fatalf("certfp stage = %q", replies)
	}
	certs, err := svc.NetworkCerts(ctx, testUsername, network.ID)
	if err != nil || certs.Active == nil || certs.Pending == nil || certs.Active.SHA512 != info.SHA512 || !bytes.Equal(activeCert(), cert) {
		t.Fatalf("after staging: %+v, %v", certs, err)
	}
	staged := certs.Pending
	replies = serviceReplies(t, dc, "certfp status")
	if len(replies) != 2 || !strings.Contains(replies[0], info.SHA512) || !strings.Contains(replies[1], staged.SHA512) {
		t.Fatalf("certfp status = %q", replies)
	}

	// Activate: swap, and activating again rolls back.
	replies = serviceReplies(t, dc, "certfp activate")
	if len(replies) != 3 || !strings.Contains(replies[0], staged.SHA512) || !strings.Contains(replies[1], info.SHA512) {
		t.Fatalf("certfp activate = %q", replies)
	}
	if fp := certfp.Fingerprints(activeCert()); fp.SHA512 != staged.SHA512 {
		t.Fatalf("active after activate = %v", fp.SHA512)
	}
	if certs, err := svc.ActivateNetworkCert(ctx, testUsername, network.ID); err != nil || certs.Active.SHA512 != info.SHA512 || !bytes.Equal(activeCert(), cert) {
		t.Fatalf("rollback = %+v, %v", certs, err)
	}

	replies = serviceReplies(t, dc, "certfp discard")
	if len(replies) != 1 || replies[0] != "Pending certificate deleted." {
		t.Fatalf("certfp discard = %q", replies)
	}
	if certs, err := svc.NetworkCerts(ctx, testUsername, network.ID); err != nil || certs.Pending != nil || certs.Active == nil {
		t.Fatalf("after discard: %+v, %v", certs, err)
	}

	// Another user can't reach the network.
	if _, err := svc.NetworkCerts(ctx, "nobody", network.ID); err == nil {
		t.Fatalf("unknown user can read certificates")
	}
	if _, err := svc.StageNetworkCert(ctx, testUsername, 9999, "ed25519", 0); err != adminapi.ErrNotFound {
		t.Fatalf("unknown network: %v", err)
	}
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
