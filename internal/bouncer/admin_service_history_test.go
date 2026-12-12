package bouncer

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/fileupload"
	"github.com/klppl/nubbe/msgstore"
	"github.com/klppl/nubbe/xirc"
)

func serviceReplies(t *testing.T, dc ircConn, command string) []string {
	t.Helper()
	dc.WriteMessage(&irc.Message{Command: "PRIVMSG", Params: []string{serviceNick, command}})
	var out []string
	for _, msg := range roundtrip(t, dc) {
		if (msg.Command == "PRIVMSG" || msg.Command == "NOTICE") && msg.Prefix != nil && msg.Prefix.Name == serviceNick {
			out = append(out, msg.Params[len(msg.Params)-1])
		}
	}
	return out
}

func testAdminHistory(t *testing.T, driver msgstore.Driver, path string) {
	srv, network, uc := startChatHistoryServer(t, driver, path)
	ctx := t.Context()
	base := time.Now().Add(-time.Hour).Truncate(time.Second)
	for i := range 30 {
		text := fmt.Sprintf("msg %d", i)
		if i == 7 {
			text = "the Needle is here"
		}
		uc.WriteMessage(&irc.Message{
			Tags:    irc.Tags{"time": xirc.FormatServerTime(base.Add(time.Duration(i) * time.Second))},
			Prefix:  &irc.Prefix{Name: "foo", User: "foo", Host: "example.org"},
			Command: "PRIVMSG",
			Params:  []string{testUsername, text},
		})
	}
	uc.WriteMessage(&irc.Message{
		Tags:    irc.Tags{"time": xirc.FormatServerTime(base.Add(time.Minute))},
		Prefix:  &irc.Prefix{Name: "bar", User: "bar", Host: "example.org"},
		Command: "NOTICE",
		Params:  []string{testUsername, "another needle"},
	})
	roundtrip(t, uc)

	svc := srv.AdminService()
	targets, err := svc.ListHistoryTargets(ctx, testUsername, network.ID)
	if err != nil || len(targets) != 2 || targets[0].Name != "bar" || targets[1].Name != "foo" {
		t.Fatalf("targets = %+v, %v", targets, err)
	}

	page, err := svc.QueryHistory(ctx, testUsername, network.ID, adminapi.HistoryQuery{Target: "FOO", Limit: 10})
	if err != nil || len(page) != 10 || page[9].Text != "msg 29" || page[0].From != "foo" {
		t.Fatalf("newest page = %+v, %v", page, err)
	}
	older, err := svc.QueryHistory(ctx, testUsername, network.ID, adminapi.HistoryQuery{Target: "foo", Before: page[0].Time, Limit: 10})
	if err != nil || len(older) != 10 || older[9].Text != "msg 19" {
		t.Fatalf("older page = %+v, %v", older, err)
	}

	found, err := svc.QueryHistory(ctx, testUsername, network.ID, adminapi.HistoryQuery{Text: "needle"})
	if err != nil || len(found) != 2 || found[0].Target != "foo" || found[1].Target != "bar" || found[1].Command != "NOTICE" {
		t.Fatalf("search = %+v, %v", found, err)
	}

	var export strings.Builder
	n, err := adminapi.ExportHistory(ctx, svc, testUsername, network.ID, adminapi.HistoryQuery{Target: "foo"}, "text", 0, &export)
	if err != nil || n != 30 || !strings.HasPrefix(export.String(), "[") || !strings.Contains(export.String(), "<foo> msg 0\n") {
		t.Fatalf("export = %d, %v: %q", n, err, export.String())
	}

	// BouncerServ, without uploads: an in-IRC summary.
	dc := createTestDownstream(t, srv)
	defer dc.Close()
	registerDownstreamConnCaps(t, dc, network)
	roundtrip(t, dc)
	replies := serviceReplies(t, dc, "history search needle")
	if len(replies) != 3 || !strings.Contains(replies[0], "foo <foo> the Needle is here") || !strings.Contains(replies[1], "-bar- another needle") {
		t.Fatalf("history search = %q", replies)
	}
	replies = serviceReplies(t, dc, "history export foo")
	if len(replies) < 3 || !strings.Contains(replies[0], "30 message(s)") || !strings.Contains(replies[len(replies)-2], "msg 29") {
		t.Fatalf("history export summary = %q", replies)
	}

	// With uploads: a download link.
	dir := t.TempDir()
	uploader, err := fileupload.New(fileupload.DriverFS, dir)
	if err != nil {
		t.Fatal(err)
	}
	cfg := *srv.Config()
	cfg.FileUploader = uploader
	cfg.HTTPIngress = "https://bnc.example"
	srv.SetConfig(&cfg)
	replies = serviceReplies(t, dc, "history export -format json foo")
	if len(replies) != 2 || !strings.Contains(replies[0], "Exported 30 message(s) from foo: https://bnc.example/uploads/") {
		t.Fatalf("history export upload = %q", replies)
	}
	var files []string
	filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			files = append(files, p)
		}
		return nil
	})
	if len(files) != 1 || !strings.HasSuffix(files[0], ".json") {
		t.Fatalf("uploaded files = %v", files)
	}
}

func TestAdminHistory(t *testing.T) {
	t.Run("db", func(t *testing.T) { testAdminHistory(t, msgstore.DriverDB, "") })
	t.Run("fs", func(t *testing.T) { testAdminHistory(t, msgstore.DriverFS, t.TempDir()) })
}

func TestAdminHistoryMemoryStore(t *testing.T) {
	srv, network, _ := startChatHistoryServer(t, msgstore.DriverMemory, "")
	_, err := srv.AdminService().ListHistoryTargets(t.Context(), testUsername, network.ID)
	if err != adminapi.ErrHistoryUnavailable {
		t.Fatalf("memory store: %v", err)
	}
}
