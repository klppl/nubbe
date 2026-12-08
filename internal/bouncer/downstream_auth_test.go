package bouncer

import (
	"context"
	"encoding/base64"
	"testing"

	"github.com/klppl/nubbe/database"
	"gopkg.in/irc.v4"
)

func TestSASLImpersonationRequiresEnabledAdmin(t *testing.T) {
	db := createTempSqliteDB(t)
	createTestUser(t, db)
	admin := database.NewUser("test-admin")
	admin.Admin, admin.Enabled = true, false
	if err := admin.SetPassword("test-password"); err != nil {
		t.Fatal(err)
	}
	if err := db.StoreUser(context.Background(), admin); err != nil {
		t.Fatal(err)
	}
	srv := NewServer(db)
	srv.Logger = newDebugLogger(t)
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	defer srv.Shutdown()
	client := createTestDownstream(t, srv)
	defer client.Close()
	write := func(command string, params ...string) {
		t.Helper()
		if err := client.WriteMessage(&irc.Message{Command: command, Params: params}); err != nil {
			t.Fatal(err)
		}
	}
	write("CAP", "REQ", "sasl")
	expectMessage(t, client, "CAP")
	write("AUTHENTICATE", "PLAIN")
	expectMessage(t, client, "AUTHENTICATE")
	payload := testUsername + "\x00" + admin.Username + "\x00test-password"
	write("AUTHENTICATE", base64.StdEncoding.EncodeToString([]byte(payload)))
	expectMessage(t, client, irc.ERR_SASLFAIL)
}
