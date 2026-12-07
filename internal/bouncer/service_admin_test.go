package bouncer

import (
	"context"
	"crypto/sha1"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/config"
)

// runServiceAs runs a BouncerServ command the way a downstream connection of
// u would: on u's goroutine. If u is nil, the command runs like on the admin
// socket. The test fails if the command doesn't complete in time.
func runServiceAs(t *testing.T, srv *Server, u *user, line string) ([]string, error) {
	t.Helper()
	words, err := splitWords(line)
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var out []string
	run := func(ctx context.Context, u *user) (struct{}, error) {
		return struct{}{}, handleServiceCommand(&serviceContext{
			Context: ctx,
			user:    u,
			srv:     srv,
			admin:   u == nil || u.Admin,
			print:   func(s string) { out = append(out, s) },
		}, words)
	}
	if u == nil {
		_, err = run(ctx, nil)
		return out, err
	}
	_, err = callUser(ctx, u, run)
	if errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("%q: timed out, likely deadlocked", line)
	}
	return out, err
}

func deleteToken(username string) string {
	h := sha1.Sum([]byte(username))
	return fmt.Sprintf("%x", h[:3])
}

func TestService_lastAdmin(t *testing.T) {
	srv, svc := startAdminTestServer(t)
	ctx := context.Background()

	if _, err := svc.CreateUser(ctx, "root", adminapi.UserParams{Password: ptr("secret"), Admin: ptr(true)}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateUser(ctx, "bob", adminapi.UserParams{Password: ptr("secret")}); err != nil {
		t.Fatal(err)
	}
	root := srv.getUser("root")

	for _, tc := range []struct {
		as   *user
		line string
	}{
		{nil, "user update root -admin false"},
		{nil, "user update root -enabled false"},
		{nil, "user delete root " + deleteToken("root")},
		{root, "user delete root " + deleteToken("root")},
	} {
		_, err := runServiceAs(t, srv, tc.as, tc.line)
		if err == nil || !strings.Contains(err.Error(), "last enabled administrator") {
			t.Errorf("%q: want last admin error, got %v", tc.line, err)
		}
	}

	st, err := svc.GetUser(ctx, "root")
	if err != nil || !st.Admin || !st.Enabled {
		t.Fatalf("root after refused changes: %+v, %v", st, err)
	}

	// Once there is another admin, root can be demoted.
	if _, err := runServiceAs(t, srv, nil, "user update bob -admin true"); err != nil {
		t.Fatal(err)
	}
	if _, err := runServiceAs(t, srv, nil, "user update root -admin false"); err != nil {
		t.Errorf("demote with another admin: %v", err)
	}
}

func TestService_sharedNetworkValidation(t *testing.T) {
	srv, svc := startAdminTestServer(t)
	ctx := context.Background()

	cfg := *srv.Config()
	cfg.UpstreamInsecure = config.UpstreamInsecureDeny
	srv.SetConfig(&cfg)

	if _, err := svc.CreateUser(ctx, testUsername, adminapi.UserParams{Password: ptr(testPassword)}); err != nil {
		t.Fatal(err)
	}
	u := srv.getUser(testUsername)

	same := func(what string, svcErr, bsErr error) {
		t.Helper()
		if svcErr == nil || bsErr == nil {
			t.Errorf("%v: want errors, got admin API: %v, BouncerServ: %v", what, svcErr, bsErr)
			return
		}
		if !errors.Is(svcErr, adminapi.ErrInvalid) {
			t.Errorf("%v: admin API error is not ErrInvalid: %v", what, svcErr)
		}
		if svcErr.Error() != bsErr.Error() {
			t.Errorf("%v: errors differ:\nadmin API:   %v\nBouncerServ: %v", what, svcErr, bsErr)
		}
	}

	for _, addr := range []string{
		"ftp://irc.example.org",
		"ircs://irc.example.org/path",
		"irc+insecure://irc.example.org", // upstream-insecure deny
	} {
		_, svcErr := svc.CreateNetwork(ctx, testUsername, adminapi.NetworkParams{Addr: ptr(addr), Enabled: ptr(false)})
		_, bsErr := runServiceAs(t, srv, u, "network create -enabled false -addr "+addr)
		same("create "+addr, svcErr, bsErr)
	}

	// Switching an existing network to an insecure transport
	n, err := svc.CreateNetwork(ctx, testUsername, adminapi.NetworkParams{Name: ptr("net"), Addr: ptr("ircs://irc.example.org"), Enabled: ptr(false)})
	if err != nil {
		t.Fatal(err)
	}
	svcErr := svc.UpdateNetwork(ctx, testUsername, n.ID, adminapi.NetworkParams{TLSInsecureSkipVerify: ptr(true)})
	_, bsErr := runServiceAs(t, srv, u, "network update net -tls-insecure-skip-verify true")
	same("update skip-verify", svcErr, bsErr)
	if !strings.Contains(bsErr.Error(), "upstream-insecure deny") {
		t.Errorf("policy error doesn't mention the policy: %v", bsErr)
	}

	// CertFP is normalized the same way: the admin API accepts the form
	// BouncerServ stores.
	fp := strings.Repeat("AB:", 31) + "AB"
	if _, err := runServiceAs(t, srv, u, "network update net -certfp "+fp); err != nil {
		t.Fatal(err)
	}
	ns, err := svc.GetNetwork(ctx, testUsername, n.ID)
	if err != nil {
		t.Fatal(err)
	}
	want := "sha-256:" + strings.Repeat("ab", 32)
	if ns.CertFP != want {
		t.Errorf("CertFP = %q, want %q", ns.CertFP, want)
	}
	if err := svc.UpdateNetwork(ctx, testUsername, n.ID, adminapi.NetworkParams{CertFP: &ns.CertFP}); err != nil {
		t.Errorf("re-submitting stored CertFP: %v", err)
	}
}

// BouncerServ commands run on the caller's user goroutine. Operations on the
// caller itself, on other users and through "user run" must not deadlock.
func TestService_noDeadlock(t *testing.T) {
	srv, svc := startAdminTestServer(t)
	ctx := context.Background()

	for _, name := range []string{"root", "bob", "carol"} {
		if _, err := svc.CreateUser(ctx, name, adminapi.UserParams{Password: ptr("secret"), Admin: ptr(name == "root")}); err != nil {
			t.Fatal(err)
		}
	}
	root := srv.getUser("root")

	for _, line := range []string{
		"user update -realname Root",
		"user update root -nick rooty -password secret2",
		"user update bob -realname Bob -max-networks 3",
		"user update bob -disable-password",
		"user status",
		"user status root",
		"network create -name test -addr ircs://irc.example.org -enabled false",
		"network update test -nick tester",
		"network status",
		"network delete test",
		"user run bob user status",
		"user run bob network create -name bobnet -addr ircs://irc.example.org -enabled false",
		"user delete bob " + deleteToken("bob"),
	} {
		if _, err := runServiceAs(t, srv, root, line); err != nil {
			t.Errorf("%q: %v", line, err)
		}
	}

	st, err := svc.GetUser(ctx, "root")
	if err != nil {
		t.Fatal(err)
	}
	if st.Realname != "Root" || st.Nick != "rooty" {
		t.Errorf("root not updated: %+v", st.User)
	}
	if _, err := svc.GetUser(ctx, "bob"); !errors.Is(err, adminapi.ErrNotFound) {
		t.Errorf("bob: want ErrNotFound, got %v", err)
	}

	// root is blocked while carol runs the command: refuse rather than wait.
	_, err = runServiceAs(t, srv, root, "user run carol user update root -realname x")
	if err == nil || !errors.Is(err, errUserBusy) {
		t.Errorf("updating the blocked caller through user run: want errUserBusy, got %v", err)
	}
	_, err = runServiceAs(t, srv, root, "user run carol user run root user status")
	if err == nil {
		t.Errorf("nested user run back into the caller: want error")
	}

	// A user deleting itself: the deletion completes once the command returns.
	carol := srv.getUser("carol")
	out, err := runServiceAs(t, srv, carol, "user delete carol "+deleteToken("carol"))
	if err != nil {
		t.Fatalf("self-delete: %v", err)
	}
	if len(out) != 1 || !strings.HasPrefix(out[0], "Goodbye carol") {
		t.Errorf("self-delete output: %q", out)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := svc.GetUser(ctx, "carol"); errors.Is(err, adminapi.ErrNotFound) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timeout waiting for carol to be deleted")
		}
		time.Sleep(10 * time.Millisecond)
	}
	select {
	case <-carol.done:
	case <-time.After(5 * time.Second):
		t.Error("carol's goroutine didn't stop")
	}
}
