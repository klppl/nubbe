package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"

	"github.com/klppl/nubbe/adminapi/memory"
	_ "github.com/klppl/nubbe/plugins/highlight"
)

func TestServerPluginAndSettingsCLI(t *testing.T) {
	svc := memory.New(memory.Options{BcryptCost: bcrypt.MinCost})
	sock := startTestAPIServer(t, svc)
	file := filepath.Join(t.TempDir(), "options")
	if err := os.WriteFile(file, []byte("keyword \"multiword phrase\"\nkeyword alert\n"), 0600); err != nil {
		t.Fatal(err)
	}
	check := func(want string, args ...string) {
		t.Helper()
		out, _, err := runCLI(t, sock, "", args...)
		if err != nil || !strings.Contains(out, want) {
			t.Fatalf("%v = %q, %v (want %q)", args, out, err, want)
		}
	}
	check("unloaded", "server", "plugin", "list")
	check("updated", "server", "plugin", "load", "highlight")
	check("updated", "server", "plugin", "config", "highlight", "-config", file)
	check("multiword phrase", "server", "plugin", "list", "-o", "json")
	check("updated", "server", "plugin", "unload", "highlight")
	check("unloaded", "server", "plugin", "list")
	check("updated", "server", "settings", "set", "max-user-networks", "-1")
	check("override", "server", "settings", "show")
	check("updated", "server", "settings", "reset", "max-user-networks")
	check("config", "server", "settings", "show")
}
