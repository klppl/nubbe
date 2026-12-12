package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/adminapi/httpapi"
	"github.com/klppl/nubbe/adminapi/memory"
)

func strPtr(s string) *string       { return &s }
func boolPtr(b bool) *bool          { return &b }
func intPtr(i int) *int             { return &i }
func slicePtr(s []string) *[]string { return &s }

func startUnixServer(t *testing.T, svc adminapi.Service, logger *slog.Logger) (string, *httpapi.Client) {
	t.Helper()
	dir, err := os.MkdirTemp("", "nb")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	sockPath := filepath.Join(dir, "api.sock")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("net.Listen unix %q: %v", sockPath, err)
	}

	ts := httptest.NewUnstartedServer(httpapi.NewHandler(svc, logger))
	ts.Listener = ln
	ts.Start()
	t.Cleanup(ts.Close)

	client := httpapi.NewClient(sockPath)
	t.Cleanup(client.CloseIdleConnections)
	return sockPath, client
}

func TestRoundTrip(t *testing.T) {
	startedAt := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	svc := memory.New(memory.Options{
		Hostname:   "bouncer.example.org",
		Version:    "1.2.3",
		StartedAt:  startedAt,
		BcryptCost: bcrypt.MinCost,
	})
	_, client := startUnixServer(t, svc, nil)
	ctx := context.Background()

	// Status before users exist
	st, err := client.ServerStatus(ctx)
	if err != nil {
		t.Fatalf("ServerStatus: %v", err)
	}
	if st.Hostname != "bouncer.example.org" || st.Version != "1.2.3" || !st.StartedAt.Equal(startedAt) || st.Users != 0 {
		t.Fatalf("unexpected ServerStatus: %+v", st)
	}

	// Empty user list
	users, err := client.ListUsers(ctx)
	if err != nil {
		t.Fatalf("ListUsers: %v", err)
	}
	if len(users) != 0 {
		t.Fatalf("expected 0 users, got %d", len(users))
	}

	// Create user
	u, err := client.CreateUser(ctx, "alice", adminapi.UserParams{
		Password:    strPtr("secret123"),
		Admin:       boolPtr(true),
		Nick:        strPtr("al"),
		Realname:    strPtr("Alice Example"),
		MaxNetworks: intPtr(5),
	})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	if u.Username != "alice" || !u.Admin || !u.Enabled || u.Nick != "al" || u.Realname != "Alice Example" || u.MaxNetworks != 5 {
		t.Fatalf("unexpected CreateUser result: %+v", u)
	}

	// Authenticate success & failure
	authUser, err := client.Authenticate(ctx, "alice", "secret123")
	if err != nil {
		t.Fatalf("Authenticate valid: %v", err)
	}
	if authUser.Username != "alice" {
		t.Fatalf("Authenticate got user %q", authUser.Username)
	}
	if _, err := client.Authenticate(ctx, "alice", "wrong"); !errors.Is(err, adminapi.ErrUnauthorized) {
		t.Fatalf("Authenticate invalid: got %v, want ErrUnauthorized", err)
	}

	// GetUser & ListUsers
	if err := svc.SetDownstreamCount("alice", 2); err != nil {
		t.Fatalf("SetDownstreamCount: %v", err)
	}
	gotUser, err := client.GetUser(ctx, "alice")
	if err != nil {
		t.Fatalf("GetUser: %v", err)
	}
	if gotUser.DownstreamCount != 2 || gotUser.Username != "alice" {
		t.Fatalf("unexpected GetUser: %+v", gotUser)
	}
	users, err = client.ListUsers(ctx)
	if err != nil || len(users) != 1 || users[0].Username != "alice" {
		t.Fatalf("ListUsers: err=%v users=%+v", err, users)
	}

	// UpdateUser
	if err := client.UpdateUser(ctx, "alice", adminapi.UserParams{
		Nick:        strPtr("alice2"),
		MaxNetworks: intPtr(10),
		Enabled:     boolPtr(true),
	}); err != nil {
		t.Fatalf("UpdateUser: %v", err)
	}
	gotUser, err = client.GetUser(ctx, "alice")
	if err != nil {
		t.Fatalf("GetUser after update: %v", err)
	}
	if gotUser.Nick != "alice2" || gotUser.MaxNetworks != 10 {
		t.Fatalf("UpdateUser not applied: %+v", gotUser)
	}

	// CreateNetwork
	netCreated, err := client.CreateNetwork(ctx, "alice", adminapi.NetworkParams{
		Name:                  strPtr("libera"),
		Addr:                  strPtr("ircs://irc.libera.chat:6697"),
		Nick:                  strPtr("al_irc"),
		Username:              strPtr("aluser"),
		Realname:              strPtr("Alice IRC"),
		Pass:                  strPtr("netpass"),
		ConnectCommands:       slicePtr([]string{"MODE al_irc +i", "PRIVMSG NickServ :IDENTIFY al_irc cmdsecret"}),
		CertFP:                strPtr(strings.Repeat("AB", 32)),
		TLSInsecureSkipVerify: boolPtr(false),
		Proxy:                 strPtr("socks5://tor:torpass@127.0.0.1:9050"),
		AutoAway:              boolPtr(true),
		Enabled:               boolPtr(true),
	})
	if err != nil {
		t.Fatalf("CreateNetwork: %v", err)
	}
	if netCreated.ID == 0 || netCreated.Name != "libera" || netCreated.Addr != "ircs://irc.libera.chat:6697" ||
		netCreated.Nick != "al_irc" || !netCreated.HasPass || !netCreated.HasConnectCommands ||
		!netCreated.AutoAway || !netCreated.Enabled {
		t.Fatalf("unexpected CreateNetwork: %+v", netCreated)
	}

	raw := httptest.NewRecorder()
	httpapi.NewHandler(svc, nil).ServeHTTP(raw, httptest.NewRequest(http.MethodGet, "/v1/users/alice/networks", nil))
	body := raw.Body.String()
	if raw.Code != http.StatusOK || strings.Contains(body, `"pass":`) || strings.Contains(body, `"connect_commands":`) ||
		strings.Contains(body, "netpass") || strings.Contains(body, "cmdsecret") ||
		!strings.Contains(body, `"has_pass":true`) || !strings.Contains(body, `"has_connect_commands":true`) ||
		!strings.Contains(body, `"connect_commands_redacted":`) || !strings.Contains(body, "IDENTIFY \\u003credacted\\u003e") ||
		strings.Contains(body, "torpass") || !strings.Contains(body, `"proxy":"socks5://tor:xxxxx@127.0.0.1:9050"`) {
		t.Fatalf("network JSON must report credential presence and redacted fields without returning secrets:\n%s", body)
	}

	// Set simulated live state and verify GetNetwork + ListNetworks + ServerStatus
	connSince := time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)
	if err := svc.SetNetworkState("alice", netCreated.ID, adminapi.Connected, "", 3, connSince); err != nil {
		t.Fatalf("SetNetworkState: %v", err)
	}

	gotNet, err := client.GetNetwork(ctx, "alice", netCreated.ID)
	if err != nil {
		t.Fatalf("GetNetwork: %v", err)
	}
	if gotNet.State != adminapi.Connected || gotNet.Channels != 3 || !gotNet.ConnectedSince.Equal(connSince) {
		t.Fatalf("unexpected GetNetwork: %+v", gotNet)
	}

	nets, err := client.ListNetworks(ctx, "alice")
	if err != nil || len(nets) != 1 || nets[0].ID != netCreated.ID {
		t.Fatalf("ListNetworks: err=%v nets=%+v", err, nets)
	}

	st, err = client.ServerStatus(ctx)
	if err != nil {
		t.Fatalf("ServerStatus: %v", err)
	}
	if st.Users != 1 || st.Downstreams != 2 || st.Upstreams != 1 {
		t.Fatalf("unexpected live ServerStatus: %+v", st)
	}

	// UpdateNetwork (including clearing ConnectCommands)
	if err := client.UpdateNetwork(ctx, "alice", netCreated.ID, adminapi.NetworkParams{
		Name:            strPtr("libera2"),
		ConnectCommands: slicePtr([]string{}),
		Enabled:         boolPtr(false),
	}); err != nil {
		t.Fatalf("UpdateNetwork: %v", err)
	}
	gotNet, err = client.GetNetwork(ctx, "alice", netCreated.ID)
	if err != nil {
		t.Fatalf("GetNetwork after update: %v", err)
	}
	if gotNet.Name != "libera2" || gotNet.HasConnectCommands || gotNet.Enabled || gotNet.State != adminapi.Disabled {
		t.Fatalf("UpdateNetwork not applied: %+v", gotNet)
	}

	// DeleteNetwork
	if err := client.DeleteNetwork(ctx, "alice", netCreated.ID); err != nil {
		t.Fatalf("DeleteNetwork: %v", err)
	}
	if _, err := client.GetNetwork(ctx, "alice", netCreated.ID); !errors.Is(err, adminapi.ErrNotFound) {
		t.Fatalf("GetNetwork after delete: got %v, want ErrNotFound", err)
	}

	// Logs
	t1 := time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)
	svc.AppendLog(adminapi.LogRecord{Time: t1, Level: slog.LevelDebug, Message: "dbg msg"})
	svc.AppendLog(adminapi.LogRecord{Time: t1.Add(time.Second), Level: slog.LevelInfo, Message: "info msg", Attrs: map[string]string{"user": "alice"}})
	svc.AppendLog(adminapi.LogRecord{Time: t1.Add(2 * time.Second), Level: slog.LevelWarn, Message: "warn msg"})
	svc.AppendLog(adminapi.LogRecord{Time: t1.Add(3 * time.Second), Level: slog.LevelError, Message: "err msg"})

	warnLogs, err := client.RecentLogs(ctx, 10, slog.LevelWarn)
	if err != nil {
		t.Fatalf("RecentLogs(warn): %v", err)
	}
	if len(warnLogs) != 2 || warnLogs[0].Message != "err msg" || warnLogs[1].Message != "warn msg" {
		t.Fatalf("unexpected warn logs: %+v", warnLogs)
	}

	limitedLogs, err := client.RecentLogs(ctx, 1, slog.LevelDebug)
	if err != nil {
		t.Fatalf("RecentLogs(limit=1): %v", err)
	}
	if len(limitedLogs) != 1 || limitedLogs[0].Message != "err msg" {
		t.Fatalf("unexpected limited logs: %+v", limitedLogs)
	}

	allLogs, err := client.RecentLogs(ctx, 0, slog.LevelDebug)
	if err != nil {
		t.Fatalf("RecentLogs(all): %v", err)
	}
	if len(allLogs) != 4 || allLogs[2].Attrs["user"] != "alice" {
		t.Fatalf("unexpected all logs: %+v", allLogs)
	}

	// DeleteUser
	if err := client.DeleteUser(ctx, "alice"); err != nil {
		t.Fatalf("DeleteUser: %v", err)
	}
	if _, err := client.GetUser(ctx, "alice"); !errors.Is(err, adminapi.ErrNotFound) {
		t.Fatalf("GetUser after delete: got %v, want ErrNotFound", err)
	}
}

type failingService struct {
	adminapi.Service
	err error
}

func (f failingService) ServerStatus(ctx context.Context) (*adminapi.ServerStatus, error) {
	return nil, f.err
}

type forbiddenAndInvalidError struct{ msg string }

func (e forbiddenAndInvalidError) Error() string { return e.msg }
func (e forbiddenAndInvalidError) Unwrap() []error {
	return []error{adminapi.ErrForbidden, adminapi.ErrInvalid}
}

func TestErrorMappingAndNoInternalLeak(t *testing.T) {
	cases := []struct {
		name       string
		svcErr     error
		wantStatus int
		wantCode   string
		wantIs     error
		wantMsg    string
		noLeakText string
	}{
		{
			name:       "not_found",
			svcErr:     adminapi.ErrNotFound,
			wantStatus: http.StatusNotFound,
			wantCode:   httpapi.CodeNotFound,
			wantIs:     adminapi.ErrNotFound,
		},
		{
			name:       "invalid",
			svcErr:     adminapi.InvalidError("bad username"),
			wantStatus: http.StatusBadRequest,
			wantCode:   httpapi.CodeInvalid,
			wantIs:     adminapi.ErrInvalid,
			wantMsg:    "bad username",
		},
		{
			name:       "forbidden",
			svcErr:     adminapi.ErrForbidden,
			wantStatus: http.StatusForbidden,
			wantCode:   httpapi.CodeForbidden,
			wantIs:     adminapi.ErrForbidden,
		},
		{
			name:       "forbidden_precedes_invalid",
			svcErr:     forbiddenAndInvalidError{"insecure upstream denied"},
			wantStatus: http.StatusForbidden,
			wantCode:   httpapi.CodeForbidden,
			wantIs:     adminapi.ErrForbidden,
			wantMsg:    "insecure upstream denied",
		},
		{
			name:       "unauthorized",
			svcErr:     adminapi.ErrUnauthorized,
			wantStatus: http.StatusUnauthorized,
			wantCode:   httpapi.CodeUnauthorized,
			wantIs:     adminapi.ErrUnauthorized,
		},
		{
			name:       "internal_never_leaked",
			svcErr:     errors.New("sqlite: secret db path /var/lib/nubbe.db corrupted"),
			wantStatus: http.StatusInternalServerError,
			wantCode:   httpapi.CodeInternal,
			wantMsg:    "internal server error",
			noLeakText: "secret db path",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var logBuf bytes.Buffer
			logger := slog.New(slog.NewTextHandler(&logBuf, nil))
			_, client := startUnixServer(t, failingService{err: tc.svcErr}, logger)

			_, err := client.ServerStatus(context.Background())
			if err == nil {
				t.Fatalf("expected error, got nil")
			}
			var apiErr *httpapi.APIError
			if !errors.As(err, &apiErr) {
				t.Fatalf("expected *APIError, got %T: %v", err, err)
			}
			if apiErr.StatusCode != tc.wantStatus {
				t.Errorf("StatusCode = %d, want %d", apiErr.StatusCode, tc.wantStatus)
			}
			if apiErr.Code != tc.wantCode {
				t.Errorf("Code = %q, want %q", apiErr.Code, tc.wantCode)
			}
			if tc.wantIs != nil && !errors.Is(err, tc.wantIs) {
				t.Errorf("errors.Is(%v, %v) = false", err, tc.wantIs)
			}
			if tc.wantMsg != "" && apiErr.Message != tc.wantMsg {
				t.Errorf("Message = %q, want %q", apiErr.Message, tc.wantMsg)
			}
			if tc.noLeakText != "" {
				if strings.Contains(apiErr.Message, tc.noLeakText) {
					t.Errorf("internal error leaked in response: %q", apiErr.Message)
				}
				if !strings.Contains(logBuf.String(), tc.noLeakText) {
					t.Errorf("internal error was not logged: %q", logBuf.String())
				}
			}
		})
	}
}

func TestRequestValidation(t *testing.T) {
	svc := memory.New(memory.Options{BcryptCost: bcrypt.MinCost})
	h := httpapi.NewHandler(svc, nil)

	doReq := func(method, path, contentType, body string) *httptest.ResponseRecorder {
		var r io.Reader
		if body != "" {
			r = strings.NewReader(body)
		}
		req := httptest.NewRequest(method, path, r)
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	assertErrResp := func(t *testing.T, rec *httptest.ResponseRecorder, wantStatus int, wantCode string) {
		t.Helper()
		if rec.Code != wantStatus {
			t.Fatalf("status = %d, want %d (body: %s)", rec.Code, wantStatus, rec.Body.String())
		}
		var er httpapi.ErrorResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &er); err != nil {
			t.Fatalf("error body is not valid JSON: %v (body: %s)", err, rec.Body.String())
		}
		if er.Code != wantCode {
			t.Fatalf("error code = %q, want %q (body: %s)", er.Code, wantCode, rec.Body.String())
		}
		if er.Error == "" {
			t.Fatalf("error message is empty")
		}
	}

	t.Run("missing_content_type", func(t *testing.T) {
		rec := doReq(http.MethodPost, "/v1/users", "", `{"username":"bob","params":{"password":"pw"}}`)
		assertErrResp(t, rec, http.StatusUnsupportedMediaType, httpapi.CodeInvalid)
	})

	t.Run("wrong_content_type", func(t *testing.T) {
		rec := doReq(http.MethodPost, "/v1/users", "text/plain", `{"username":"bob","params":{"password":"pw"}}`)
		assertErrResp(t, rec, http.StatusUnsupportedMediaType, httpapi.CodeInvalid)
	})

	t.Run("content_type_with_charset_accepted", func(t *testing.T) {
		rec := doReq(http.MethodPost, "/v1/users", "application/json; charset=utf-8", `{"username":"bob","params":{"password":"pw"}}`)
		if rec.Code != http.StatusCreated {
			t.Fatalf("status = %d, want 201 (body: %s)", rec.Code, rec.Body.String())
		}
	})

	t.Run("unknown_json_field_rejected", func(t *testing.T) {
		rec := doReq(http.MethodPost, "/v1/users", "application/json", `{"username":"carol","bogus":true,"params":{"password":"pw"}}`)
		assertErrResp(t, rec, http.StatusBadRequest, httpapi.CodeInvalid)
	})

	t.Run("unknown_nested_json_field_rejected", func(t *testing.T) {
		rec := doReq(http.MethodPatch, "/v1/users/bob", "application/json", `{"nick":"b","unknown_field":1}`)
		assertErrResp(t, rec, http.StatusBadRequest, httpapi.CodeInvalid)
	})

	t.Run("trailing_json_rejected", func(t *testing.T) {
		rec := doReq(http.MethodPatch, "/v1/users/bob", "application/json", `{"nick":"b"}{"nick":"c"}`)
		assertErrResp(t, rec, http.StatusBadRequest, httpapi.CodeInvalid)
	})

	t.Run("empty_body_rejected", func(t *testing.T) {
		rec := doReq(http.MethodPatch, "/v1/users/bob", "application/json", "")
		assertErrResp(t, rec, http.StatusBadRequest, httpapi.CodeInvalid)
	})

	t.Run("body_limit_exceeded", func(t *testing.T) {
		big := `{"nick":"` + strings.Repeat("a", httpapi.MaxBodyBytes+100) + `"}`
		rec := doReq(http.MethodPatch, "/v1/users/bob", "application/json", big)
		assertErrResp(t, rec, http.StatusRequestEntityTooLarge, httpapi.CodeInvalid)
	})

	t.Run("invalid_network_id", func(t *testing.T) {
		for _, path := range []string{
			"/v1/users/bob/networks/notanumber",
			"/v1/users/bob/networks/0",
			"/v1/users/bob/networks/-1",
			"/v1/users/bob/networks/0/channels",
			"/v1/users/bob/networks/-3/channels",
		} {
			rec := doReq(http.MethodGet, path, "", "")
			assertErrResp(t, rec, http.StatusBadRequest, httpapi.CodeInvalid)
		}
	})

	t.Run("invalid_logs_query", func(t *testing.T) {
		rec := doReq(http.MethodGet, "/v1/logs?limit=-5", "", "")
		assertErrResp(t, rec, http.StatusBadRequest, httpapi.CodeInvalid)

		rec = doReq(http.MethodGet, "/v1/logs?level=bogus", "", "")
		assertErrResp(t, rec, http.StatusBadRequest, httpapi.CodeInvalid)

		// "warning" alias should be accepted
		rec = doReq(http.MethodGet, "/v1/logs?level=warning", "", "")
		if rec.Code != http.StatusOK {
			t.Fatalf("level=warning: status = %d, want 200", rec.Code)
		}
	})

	t.Run("unknown_route_404_json", func(t *testing.T) {
		rec := doReq(http.MethodGet, "/v1/does-not-exist", "", "")
		assertErrResp(t, rec, http.StatusNotFound, httpapi.CodeNotFound)
	})

	t.Run("method_not_allowed_405_json", func(t *testing.T) {
		rec := doReq(http.MethodDelete, "/v1/status", "", "")
		assertErrResp(t, rec, http.StatusMethodNotAllowed, httpapi.CodeInvalid)
		allow := rec.Header().Get("Allow")
		if allow != "GET, HEAD" && allow != http.MethodGet {
			t.Errorf("Allow = %q, want GET, HEAD", allow)
		}

		// Routes registered via method patterns also return 405 JSON (not 404).
		rec = doReq(http.MethodPost, "/v1/users/bob/sessions", "{}", "application/json")
		assertErrResp(t, rec, http.StatusMethodNotAllowed, httpapi.CodeInvalid)
		if rec.Header().Get("Allow") == "" {
			t.Errorf("expected Allow header on 405 for /v1/users/bob/sessions")
		}
	})
}

// Operation flags that aren't stored fields must still cross the wire.
func TestOperationFlags(t *testing.T) {
	svc := memory.New(memory.Options{BcryptCost: bcrypt.MinCost})
	_, client := startUnixServer(t, svc, nil)
	ctx := context.Background()

	pw := "secret"
	zero := 0
	if _, err := client.CreateUser(ctx, "alice", adminapi.UserParams{Password: &pw, MaxNetworks: &zero}); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}

	addr := "ircs://irc.example.org"
	if _, err := client.CreateNetwork(ctx, "alice", adminapi.NetworkParams{Addr: &addr}); !errors.Is(err, adminapi.ErrInvalid) {
		t.Fatalf("CreateNetwork over limit: want ErrInvalid, got %v", err)
	}
	if _, err := client.CreateNetwork(ctx, "alice", adminapi.NetworkParams{Addr: &addr, IgnoreLimit: true}); err != nil {
		t.Fatalf("CreateNetwork with IgnoreLimit: %v", err)
	}

	if err := client.UpdateUser(ctx, "alice", adminapi.UserParams{DisablePassword: true}); err != nil {
		t.Fatalf("UpdateUser DisablePassword: %v", err)
	}
	if _, err := client.Authenticate(ctx, "alice", pw); !errors.Is(err, adminapi.ErrUnauthorized) {
		t.Errorf("Authenticate after DisablePassword: want ErrUnauthorized, got %v", err)
	}
}
