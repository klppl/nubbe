package webadmin_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/adminapi/memory"
	"github.com/klppl/nubbe/webadmin"
)

type countingService struct {
	*memory.Service
	getUserCalls atomic.Int64
}

func (c *countingService) GetUser(ctx context.Context, username string) (*adminapi.UserStatus, error) {
	c.getUserCalls.Add(1)
	return c.Service.GetUser(ctx, username)
}

func TestSessionVerifyCacheHitExpiryInvalidationAndRace(t *testing.T) {
	base := memory.New(memory.Options{BcryptCost: bcrypt.MinCost})
	ctx := context.Background()
	if _, err := base.CreateUser(ctx, "admin", adminapi.UserParams{
		Password: strPtr("adminpass"),
		Admin:    boolPtr(true),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := base.CreateUser(ctx, "alice", adminapi.UserParams{
		Password: strPtr("alicepass"),
	}); err != nil {
		t.Fatal(err)
	}

	svc := &countingService{Service: base}
	const ttl = 120 * time.Millisecond
	h, err := webadmin.New(svc, webadmin.Options{
		SessionVerifyCacheTTL: ttl,
	})
	if err != nil {
		t.Fatal(err)
	}
	env := &testEnv{svc: base, h: h}

	sess, csrf := env.login(t, "/", "admin", "adminpass")
	// env.login fetched "/" once (populating the cache for this session).
	afterLogin := svc.getUserCalls.Load()
	if afterLogin == 0 {
		t.Fatalf("expected initial GetUser call on first authenticated request")
	}

	// Repeated requests within TTL must hit the session cache and not call GetUser.
	for i := 0; i < 5; i++ {
		req := httptest.NewRequest(http.MethodGet, "/users", nil)
		req.AddCookie(sess)
		rec := env.do(req)
		if rec.Code != http.StatusOK {
			t.Fatalf("request %d: status = %d, want 200", i, rec.Code)
		}
	}
	if got := svc.getUserCalls.Load(); got != afterLogin {
		t.Fatalf("GetUser calls within TTL = %d, want %d (cached)", got, afterLogin)
	}

	// Concurrent reads under -race.
	var wg sync.WaitGroup
	for g := 0; g < 6; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 5; i++ {
				req := httptest.NewRequest(http.MethodGet, "/users", nil)
				req.AddCookie(sess)
				rec := env.do(req)
				if rec.Code != http.StatusOK {
					t.Errorf("concurrent GET /users = %d", rec.Code)
				}
			}
		}()
	}
	wg.Wait()

	// After TTL expires, requireAuth re-verifies with GetUser.
	time.Sleep(ttl + 30*time.Millisecond)
	req := httptest.NewRequest(http.MethodGet, "/users", nil)
	req.AddCookie(sess)
	if rec := env.do(req); rec.Code != http.StatusOK {
		t.Fatalf("after TTL GET /users = %d, want 200", rec.Code)
	}
	if got := svc.getUserCalls.Load(); got <= afterLogin {
		t.Fatalf("expected GetUser to be called again after TTL expiry (got %d, was %d)", got, afterLogin)
	}

	// Password change via webadmin immediately invalidates the user's cached session.
	aliceSess, aliceCSRF := env.login(t, "/", "alice", "alicepass")
	form := url.Values{
		"csrf_token": {aliceCSRF},
		"password":   {"newalicepass"},
	}
	editReq := httptest.NewRequest(http.MethodPost, "/users/alice/edit", strings.NewReader(form.Encode()))
	editReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	editReq.AddCookie(aliceSess)
	if rec := env.do(editReq); rec.Code != http.StatusSeeOther {
		t.Fatalf("POST /users/alice/edit = %d, want 303", rec.Code)
	}
	// Next request with the old session must immediately redirect to /login (not serve stale cache).
	checkReq := httptest.NewRequest(http.MethodGet, "/users/alice/networks", nil)
	checkReq.AddCookie(aliceSess)
	checkRec := env.do(checkReq)
	if checkRec.Code != http.StatusSeeOther || !strings.HasPrefix(checkRec.Header().Get("Location"), "/login") {
		t.Fatalf("after password change: status=%d location=%q, want 303 /login", checkRec.Code, checkRec.Header().Get("Location"))
	}

	// Logout immediately invalidates the admin session.
	logoutForm := url.Values{"csrf_token": {csrf}}
	logoutReq := httptest.NewRequest(http.MethodPost, "/logout", strings.NewReader(logoutForm.Encode()))
	logoutReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	logoutReq.AddCookie(sess)
	if rec := env.do(logoutReq); rec.Code != http.StatusSeeOther {
		t.Fatalf("POST /logout = %d, want 303", rec.Code)
	}
	afterLogoutReq := httptest.NewRequest(http.MethodGet, "/users", nil)
	afterLogoutReq.AddCookie(sess)
	if rec := env.do(afterLogoutReq); rec.Code != http.StatusSeeOther {
		t.Fatalf("after logout GET /users = %d, want 303", rec.Code)
	}
}
