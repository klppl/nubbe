package webadmin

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

	"github.com/klppl/nubbe/adminapi"
)

type blockedLoginService struct {
	adminapi.Service
	entered chan struct{}
	release chan struct{}
}

func (s *blockedLoginService) Authenticate(ctx context.Context, username, password string) (*adminapi.User, error) {
	s.entered <- struct{}{}
	<-s.release
	return nil, adminapi.ErrUnauthorized
}

func TestLoginAttemptsReserveBudgetConcurrently(t *testing.T) {
	rl := newRateLimiter(10, time.Minute, nil)
	var accepted atomic.Int32
	var workers sync.WaitGroup
	for range 64 {
		workers.Go(func() {
			if rl.reserve("alice") {
				accepted.Add(1)
			}
		})
	}
	workers.Wait()
	if got := accepted.Load(); got != 10 {
		t.Fatalf("accepted %d attempts, want 10", got)
	}
}

func TestLoginBoundsConcurrentAuthentication(t *testing.T) {
	svc := &blockedLoginService{entered: make(chan struct{}, 16), release: make(chan struct{})}
	var workers sync.WaitGroup
	defer func() { close(svc.release); workers.Wait() }()
	handler, err := New(svc, Options{})
	if err != nil {
		t.Fatal(err)
	}
	post := func(username string) *httptest.ResponseRecorder {
		form := url.Values{"username": {username}, "csrf_token": {"test-token"}}
		req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.AddCookie(&http.Cookie{Name: loginCSRFCookieName, Value: "test-token"})
		out := httptest.NewRecorder()
		handler.ServeHTTP(out, req)
		return out
	}
	for range 4 {
		workers.Go(func() { post("alice") })
	}
	for range 4 {
		select {
		case <-svc.entered:
		case <-time.After(2 * time.Second):
			t.Fatal("expected authentication to start")
		}
	}
	if got := post(strings.Repeat("x", 257)).Code; got != http.StatusBadRequest {
		t.Errorf("oversized username status %d", got)
	}
	result := make(chan *httptest.ResponseRecorder, 1)
	workers.Go(func() { result <- post("bob") })
	select {
	case out := <-result:
		if out.Code != http.StatusTooManyRequests {
			t.Fatalf("excess login status = %d", out.Code)
		}
	case <-svc.entered:
		t.Fatal("excess login reached authentication")
	case <-time.After(2 * time.Second):
		t.Fatal("excess login did not receive a response")
	}
}
