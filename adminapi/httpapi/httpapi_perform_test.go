package httpapi_test

import (
	"context"
	"slices"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/adminapi/memory"
)

func TestPerformCommandsHTTP(t *testing.T) {
	svc := memory.New(memory.Options{BcryptCost: bcrypt.MinCost})
	_, client := startUnixServer(t, svc, nil)
	ctx := context.Background()

	if _, err := client.CreateUser(ctx, "alice", adminapi.UserParams{Password: strPtr("secret123")}); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	net, err := client.CreateNetwork(ctx, "alice", adminapi.NetworkParams{
		Addr: strPtr("ircs://irc.libera.chat"),
		Name: strPtr("libera"),
	})
	if err != nil {
		t.Fatalf("CreateNetwork: %v", err)
	}

	// Add three commands (including one with credentials).
	got, err := client.EditConnectCommands(ctx, "alice", net.ID, adminapi.ConnectCommandEdit{
		Action:  adminapi.ConnectCommandAdd,
		Command: "PRIVMSG NickServ :IDENTIFY alice hunter2",
	})
	if err != nil {
		t.Fatalf("add 1: %v", err)
	}
	want1 := []string{"PRIVMSG NickServ :IDENTIFY <redacted>"}
	if !slices.Equal(got, want1) {
		t.Fatalf("after add 1 = %q, want %q", got, want1)
	}
	for _, line := range got {
		if strings.Contains(line, "hunter2") {
			t.Fatalf("credential leaked: %q", line)
		}
	}

	got, err = client.EditConnectCommands(ctx, "alice", net.ID, adminapi.ConnectCommandEdit{
		Action:  adminapi.ConnectCommandAdd,
		Command: "MODE %nick% +i",
	})
	if err != nil {
		t.Fatalf("add 2: %v", err)
	}
	zero := 0
	got, err = client.EditConnectCommands(ctx, "alice", net.ID, adminapi.ConnectCommandEdit{
		Action:  adminapi.ConnectCommandAdd,
		Command: "MODE %nick% +x",
		Index:   &zero,
	})
	if err != nil {
		t.Fatalf("insert at 0: %v", err)
	}
	want := []string{"MODE %nick% +x", "PRIVMSG NickServ :IDENTIFY <redacted>", "MODE %nick% +i"}
	if !slices.Equal(got, want) {
		t.Fatalf("after insert = %q, want %q", got, want)
	}

	// Move index 2 to 0.
	two := 2
	got, err = client.EditConnectCommands(ctx, "alice", net.ID, adminapi.ConnectCommandEdit{
		Action:  adminapi.ConnectCommandMove,
		Index:   &two,
		ToIndex: 0,
	})
	if err != nil {
		t.Fatalf("move: %v", err)
	}
	want = []string{"MODE %nick% +i", "MODE %nick% +x", "PRIVMSG NickServ :IDENTIFY <redacted>"}
	if !slices.Equal(got, want) {
		t.Fatalf("after move = %q, want %q", got, want)
	}

	// GetNetwork exposes connect_commands_redacted without leaking credentials.
	ns, err := client.GetNetwork(ctx, "alice", net.ID)
	if err != nil {
		t.Fatalf("GetNetwork: %v", err)
	}
	if !ns.HasConnectCommands || !slices.Equal(ns.ConnectCommandsRedacted, want) {
		t.Fatalf("GetNetwork redacted = %q (has=%v), want %q", ns.ConnectCommandsRedacted, ns.HasConnectCommands, want)
	}

	// Remove index 1.
	one := 1
	got, err = client.EditConnectCommands(ctx, "alice", net.ID, adminapi.ConnectCommandEdit{
		Action: adminapi.ConnectCommandRemove,
		Index:  &one,
	})
	if err != nil {
		t.Fatalf("remove: %v", err)
	}
	want = []string{"MODE %nick% +i", "PRIVMSG NickServ :IDENTIFY <redacted>"}
	if !slices.Equal(got, want) {
		t.Fatalf("after remove = %q, want %q", got, want)
	}

	// Clear.
	got, err = client.EditConnectCommands(ctx, "alice", net.ID, adminapi.ConnectCommandEdit{
		Action: adminapi.ConnectCommandClear,
	})
	if err != nil {
		t.Fatalf("clear: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("after clear = %q, want empty", got)
	}

	// Invalid command rejected.
	if _, err := client.EditConnectCommands(ctx, "alice", net.ID, adminapi.ConnectCommandEdit{
		Action:  adminapi.ConnectCommandAdd,
		Command: "@bad ",
	}); err == nil {
		t.Fatal("expected error for invalid raw IRC command")
	}
}
