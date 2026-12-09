package bouncer

import (
	"io"
	"slices"
	"testing"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/msgstore"
)

// TestAuditHistoryExportAndCertRotation checks that history exports and
// certificate rotation steps are recorded in the audit log.
func TestAuditHistoryExportAndCertRotation(t *testing.T) {
	srv, network, uc := startChatHistoryServer(t, msgstore.DriverDB, "")
	roundtrip(t, uc)
	svc := srv.AdminService()
	ctx := adminapi.WithAuditActor(t.Context(), adminapi.AuditActor{Surface: "web", Name: testUsername})

	if _, err := adminapi.ExportHistory(ctx, svc, testUsername, network.ID, adminapi.HistoryQuery{Target: "#go"}, "text", 0, io.Discard); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.StageNetworkCert(ctx, testUsername, network.ID, "ed25519", 0); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ActivateNetworkCert(ctx, testUsername, network.ID); err != nil {
		t.Fatal(err)
	}
	if err := svc.DiscardPendingNetworkCert(ctx, testUsername, network.ID); err != nil {
		t.Fatal(err)
	}

	entries, err := svc.ListAudit(t.Context(), 100)
	if err != nil {
		t.Fatal(err)
	}
	var actions []string
	for _, e := range entries {
		if e.Surface == "web" && e.Actor == testUsername && e.Outcome == "success" {
			actions = append(actions, e.Action)
		}
	}
	for _, want := range []string{
		"history.export",
		"credentials.network-certificate.stage",
		"credentials.network-certificate.activate",
		"credentials.network-certificate.discard",
	} {
		if !slices.Contains(actions, want) {
			t.Errorf("audit log lacks %q: %v", want, actions)
		}
	}
	if n := countString(actions, "history.export"); n != 1 {
		t.Errorf("history export recorded %d times, want 1", n)
	}
}

func countString(l []string, s string) int {
	n := 0
	for _, v := range l {
		if v == s {
			n++
		}
	}
	return n
}
