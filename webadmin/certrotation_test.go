package webadmin_test

import (
	"bytes"
	"context"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/klppl/nubbe/internal/certfp"
	"github.com/klppl/nubbe/webadmin"
)

func TestCertRotationPage(t *testing.T) {
	env := newTestEnv(t, webadmin.Options{})
	netID := aliceNetworkID(t, env)
	sess, csrf := env.login(t, "/", "alice", "alicepass")
	base := fmt.Sprintf("/users/alice/networks/%d/auth", netID)

	key, cert, err := certfp.Generate("ed25519", 0)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	pem.Encode(&buf, &pem.Block{Type: "CERTIFICATE", Bytes: cert})
	pem.Encode(&buf, &pem.Block{Type: "PRIVATE KEY", Bytes: key})
	fp := certfp.Fingerprints(cert)

	rec := env.postForm(sess, base+"/cert/import", url.Values{"csrf_token": {csrf}, "pem": {buf.String()}, "pending": {"on"}})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("import = %d: %s", rec.Code, rec.Body.String())
	}
	body := env.get(sess, base).Body.String()
	if !strings.Contains(body, fp.SHA512) || !strings.Contains(body, "Activate pending certificate") || !strings.Contains(body, "imported as pending") {
		t.Fatalf("auth page after import: %s", body)
	}
	if rec := env.postForm(sess, base+"/cert/activate", url.Values{"csrf_token": {csrf}}); rec.Code != http.StatusSeeOther {
		t.Fatalf("activate = %d", rec.Code)
	}
	certs, err := env.svc.NetworkCerts(context.Background(), "alice", netID)
	if err != nil || certs.Active == nil || certs.Active.SHA512 != fp.SHA512 || certs.Pending != nil {
		t.Fatalf("after activate: %+v, %v", certs, err)
	}
	if rec := env.postForm(sess, base+"/cert/import", url.Values{"csrf_token": {csrf}, "pem": {"junk"}}); rec.Code != http.StatusBadRequest {
		t.Errorf("bad PEM = %d", rec.Code)
	}
	if rec := env.postForm(sess, base+"/cert/stage", url.Values{"csrf_token": {csrf}, "key_type": {"ed25519"}}); rec.Code != http.StatusSeeOther {
		t.Errorf("stage = %d", rec.Code)
	}
	if rec := env.postForm(sess, base+"/cert/discard", url.Values{"csrf_token": {}}); rec.Code != http.StatusForbidden {
		t.Errorf("discard without CSRF token = %d", rec.Code)
	}
}
