package bouncer

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/adminapi/httpapi"
)

func TestAppPasswordsEndToEnd(t *testing.T) {
	srv, svc := startAdminTestServer(t)
	ctx := t.Context()
	if _, err := svc.CreateUser(ctx, testUsername, adminapi.UserParams{Password: ptr(testPassword), Admin: ptr(true)}); err != nil {
		t.Fatal(err)
	}
	write := func(c ircConn, command string, params ...string) {
		t.Helper()
		if err := c.WriteMessage(&irc.Message{Command: command, Params: params}); err != nil {
			t.Fatal(err)
		}
	}
	newClient := func() ircConn {
		c := createTestDownstream(t, srv)
		t.Cleanup(func() { c.Close() })
		return c
	}
	register := func(c ircConn, device string) {
		write(c, "NICK", testUsername)
		write(c, "USER", testUsername+"@"+device, "0", "*", testUsername)
		expectMessage(t, c, irc.RPL_WELCOME)
	}
	master := newClient()
	write(master, "PASS", testPassword)
	register(master, "desktop")
	write(master, "PRIVMSG", "*nubbe", "app-password create phone")
	reply := readUntil(t, master, "new app password", func(msg *irc.Message) bool {
		return msg.Command == "PRIVMSG" && len(msg.Params) > 1 && strings.HasPrefix(msg.Params[1], "App-password ")
	}, nil)
	token := strings.TrimPrefix(reply.Params[1], "App-password ")
	if strings.Contains(redactIRCLine(reply), token) {
		t.Fatal("BouncerServ response includes the app password in debug output")
	}

	api := httpapi.NewHandler(svc, nil)
	request := func(method, path, body string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		api.ServeHTTP(rec, req)
		return rec
	}
	path := "/v1/users/" + testUsername + "/app-passwords"
	rec := request(http.MethodGet, path, "")
	var items []adminapi.AppPassword
	if err := json.Unmarshal(rec.Body.Bytes(), &items); rec.Code != http.StatusOK || err != nil || len(items) != 1 || items[0].Name != "phone" || strings.Contains(rec.Body.String(), token) {
		t.Fatalf("app password inventory invalid, status %d, entries %d, error %v", rec.Code, len(items), err)
	}
	if _, err := svc.Authenticate(ctx, testUsername, token); !errors.Is(err, adminapi.ErrUnauthorized) {
		t.Fatal("browser password verification allowed an app password")
	}
	credentials, err := json.Marshal(httpapi.AuthenticateRequest{Username: testUsername, Password: token})
	if err != nil {
		t.Fatal(err)
	}
	if got := request(http.MethodPost, "/v1/authenticate", string(credentials)).Code; got != http.StatusOK {
		t.Fatalf("Unix credential verification = %d", got)
	}

	plain, sasl := newClient(), newClient()
	write(plain, "PASS", token)
	register(plain, "phone-pass")
	write(sasl, "CAP", "REQ", "sasl")
	expectMessage(t, sasl, "CAP")
	write(sasl, "AUTHENTICATE", "PLAIN")
	expectMessage(t, sasl, "AUTHENTICATE")
	payload := "\x00" + testUsername + "@phone-sasl\x00" + token
	write(sasl, "AUTHENTICATE", base64.StdEncoding.EncodeToString([]byte(payload)))
	expectMessage(t, sasl, irc.RPL_SASLSUCCESS)
	write(sasl, "CAP", "END")
	register(sasl, "phone-sasl")

	write(plain, "PRIVMSG", "*nubbe", "app-password create replacement")
	readUntil(t, plain, "creation denied from app password", func(msg *irc.Message) bool {
		return msg.Command == "PRIVMSG" && len(msg.Params) > 1 && strings.Contains(msg.Params[1], "forbidden")
	}, nil)

	sessions, err := svc.ListSessions(ctx, testUsername)
	if err != nil || len(sessions) != 3 {
		t.Fatalf("session inventory = %+v, %v", sessions, err)
	}
	for _, session := range sessions {
		if strings.HasPrefix(session.ClientName, "phone-") && (session.AppPasswordID != items[0].ID || session.AppPasswordName != "phone") {
			t.Fatalf("missing app password metadata: %+v", session)
		}
	}
	if got := request(http.MethodDelete, path+"/"+items[0].ID, "").Code; got != http.StatusNoContent {
		t.Fatalf("delete app password = %d", got)
	}
	expectClosedSession(t, plain)
	expectClosedSession(t, sasl)
	sessions, err = svc.ListSessions(ctx, testUsername)
	if err != nil || len(sessions) != 1 || sessions[0].ClientName != "desktop" {
		t.Fatalf("remaining session inventory = %+v, %v", sessions, err)
	}
	if got := request(http.MethodPost, "/v1/authenticate", string(credentials)).Code; got != http.StatusUnauthorized {
		t.Fatalf("revoked credential verification = %d", got)
	}
}
