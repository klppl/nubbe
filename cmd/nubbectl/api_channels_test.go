package main

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/adminapi/httpapi"
	"github.com/klppl/nubbe/adminapi/memory"
)

func TestAPIChannelCommands(t *testing.T) {
	svc := memory.New(memory.Options{BcryptCost: bcrypt.MinCost})
	ctx := context.Background()
	pw := "pw"
	if _, err := svc.CreateUser(ctx, "alice", adminapi.UserParams{Password: &pw}); err != nil {
		t.Fatal(err)
	}
	addr := "ircs://irc.example.org"
	n, err := svc.CreateNetwork(ctx, "alice", adminapi.NetworkParams{Addr: &addr})
	if err != nil {
		t.Fatal(err)
	}
	id := strconv.FormatInt(n.ID, 10)
	sock := startTestAPIServer(t, svc)

	out, _, err := runCLI(t, sock, "", "channel", "create", "alice", id, "#go", "-key", "hunter2", "-detach-after", "30m", "-relay-detached", "message")
	if err != nil || !strings.Contains(out, "created channel #go") {
		t.Fatalf("channel create: %q, %v", out, err)
	}
	if _, _, err := runCLI(t, sock, "", "channel", "create", "alice", id, "nochan"); err == nil || !strings.Contains(err.Error(), "not a channel name") {
		t.Errorf("invalid create: %v", err)
	}
	if _, _, err := runCLI(t, sock, "", "channel", "create", "alice", id, "#x", "-detach-after", "soon"); err == nil {
		t.Errorf("invalid -detach-after accepted")
	}
	_ = svc.SetChannelState("alice", n.ID, "#go", true, "Gophers", 9)

	out, _, err = runCLI(t, sock, "", "channel", "list", "alice", id)
	if err != nil {
		t.Fatalf("channel list: %v", err)
	}
	if !strings.Contains(out, "#go") || !strings.Contains(out, "joined") || !strings.Contains(out, "Gophers") || !strings.Contains(out, "30m0s") || strings.Contains(out, "hunter2") {
		t.Errorf("channel list text:\n%s", out)
	}

	out, _, err = runCLI(t, sock, "", "channel", "list", "alice", id, "-o", "json")
	if err != nil {
		t.Fatalf("channel list json: %v", err)
	}
	var dtos []httpapi.ChannelStatus
	if err := json.Unmarshal([]byte(out), &dtos); err != nil {
		t.Fatalf("unmarshal: %v\n%s", err, out)
	}
	if len(dtos) != 1 || dtos[0].Name != "#go" || !dtos[0].HasKey || dtos[0].Members != 9 || strings.Contains(out, "hunter2") {
		t.Errorf("channel list json: %s", out)
	}

	out, _, err = runCLI(t, sock, "", "channel", "update", "alice", id, "#GO", "-detached", "-reattach-on", "highlight")
	if err != nil || !strings.Contains(out, "updated channel #GO") {
		t.Fatalf("channel update: %q, %v", out, err)
	}
	if _, _, err := runCLI(t, sock, "", "channel", "update", "alice", id, "#go"); err == nil {
		t.Errorf("update without fields accepted")
	}

	out, _, err = runCLI(t, sock, "", "channel", "show", "alice", id, "#go")
	if err != nil {
		t.Fatalf("channel show: %v", err)
	}
	for _, want := range []string{"Detached:", "true", "Key:", "(set)", "ReattachOn:", "highlight", "RelayDetached:", "message"} {
		if !strings.Contains(out, want) {
			t.Errorf("channel show missing %q:\n%s", want, out)
		}
	}
	ch, _ := svc.GetChannel(ctx, "alice", n.ID, "#go")
	if !ch.Detached || ch.DetachAfter != 30*time.Minute || ch.Key != "hunter2" {
		t.Errorf("stored channel: %+v", ch)
	}

	out, _, err = runCLI(t, sock, "", "channel", "show", "alice", id, "#go", "-o", "json")
	if err != nil || !strings.Contains(out, `"reattach_on": "highlight"`) {
		t.Errorf("channel show json: %q, %v", out, err)
	}

	out, _, err = runCLI(t, sock, "", "channel", "delete", "alice", id, "#go", "-o", "json")
	if err != nil || !strings.Contains(out, `"deleted": true`) {
		t.Fatalf("channel delete: %q, %v", out, err)
	}
	if _, _, err := runCLI(t, sock, "", "channel", "show", "alice", id, "#go"); err == nil {
		t.Errorf("show after delete succeeded")
	}

	for _, args := range [][]string{
		{"channel"},
		{"channel", "bogus"},
		{"channel", "list", "alice"},
		{"channel", "list", "alice", "x"},
		{"channel", "show", "alice", id},
	} {
		if _, _, err := runCLI(t, sock, "", args...); err == nil {
			t.Errorf("%q: expected an error", args)
		}
	}
}
