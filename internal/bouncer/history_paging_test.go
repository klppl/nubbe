package bouncer

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/msgstore"
	"github.com/klppl/nubbe/xirc"
)

// testHistoryPagingTies stores more messages with the same timestamp than
// fit in a page, in two targets, and checks that paging (browse, search and
// export) neither skips nor repeats any of them.
func testHistoryPagingTies(t *testing.T, driver msgstore.Driver, path string) {
	srv, network, uc := startChatHistoryServer(t, driver, path)
	ctx := t.Context()
	// The fs store keeps seconds: one second is a tie for both stores.
	same := time.Now().Add(-time.Hour).Truncate(time.Second)
	const perTarget = 25
	for _, nick := range []string{"alice", "bob"} {
		uc.WriteMessage(&irc.Message{
			Tags:    irc.Tags{"time": xirc.FormatServerTime(same.Add(-time.Minute))},
			Prefix:  &irc.Prefix{Name: nick, User: nick, Host: "example.org"},
			Command: "PRIVMSG",
			Params:  []string{testUsername, nick + " early needle"},
		})
		for i := range perTarget {
			uc.WriteMessage(&irc.Message{
				Tags:    irc.Tags{"time": xirc.FormatServerTime(same)},
				Prefix:  &irc.Prefix{Name: nick, User: nick, Host: "example.org"},
				Command: "PRIVMSG",
				Params:  []string{testUsername, fmt.Sprintf("%s needle %02d", nick, i)},
			})
		}
	}
	roundtrip(t, uc)
	svc := srv.AdminService()

	// pageAll follows the cursor of each page's oldest message.
	pageAll := func(q adminapi.HistoryQuery) []string {
		t.Helper()
		var all []string
		for range 100 {
			page, err := svc.QueryHistory(ctx, testUsername, network.ID, q)
			if err != nil {
				t.Fatal(err)
			}
			for i := len(page) - 1; i >= 0; i-- {
				all = append([]string{page[i].Target + ": " + page[i].Text}, all...)
			}
			if len(page) < q.Limit {
				return all
			}
			if page[0].Cursor == "" {
				t.Fatal("message without a cursor")
			}
			q.Cursor = page[0].Cursor
		}
		t.Fatal("paging does not end")
		return nil
	}
	checkAll := func(what string, got []string, targets ...string) {
		t.Helper()
		want := 0
		seen := map[string]bool{}
		for _, s := range got {
			if seen[s] {
				t.Errorf("%s: %q twice", what, s)
			}
			seen[s] = true
		}
		for _, nick := range targets {
			want += perTarget + 1
			for i := range perTarget {
				if s := fmt.Sprintf("%s: %s needle %02d", nick, nick, i); !seen[s] {
					t.Errorf("%s: %q skipped", what, s)
				}
			}
		}
		if len(got) != want {
			t.Errorf("%s: %d messages, want %d", what, len(got), want)
		}
	}

	checkAll("browse", pageAll(adminapi.HistoryQuery{Target: "alice", Limit: 7}), "alice")
	checkAll("search", pageAll(adminapi.HistoryQuery{Text: "needle", Limit: 7}), "alice", "bob")

}

func TestHistoryPagingTies(t *testing.T) {
	t.Run("db", func(t *testing.T) { testHistoryPagingTies(t, msgstore.DriverDB, "") })
	t.Run("fs", func(t *testing.T) { testHistoryPagingTies(t, msgstore.DriverFS, t.TempDir()) })
}

// testHistoryExportTies exports more tied messages than one export page
// (MaxHistoryLimit) holds.
func testHistoryExportTies(t *testing.T, driver msgstore.Driver, path string) {
	srv, network, uc := startChatHistoryServer(t, driver, path)
	same := time.Now().Add(-time.Hour).Truncate(time.Second)
	total := adminapi.MaxHistoryLimit + 50
	for i := range total {
		at := same
		if i == 0 {
			at = same.Add(-time.Minute)
		}
		uc.WriteMessage(&irc.Message{
			Tags:    irc.Tags{"time": xirc.FormatServerTime(at)},
			Prefix:  &irc.Prefix{Name: "carol", User: "carol", Host: "example.org"},
			Command: "PRIVMSG",
			Params:  []string{testUsername, fmt.Sprintf("line %04d", i)},
		})
	}
	roundtrip(t, uc)
	var export strings.Builder
	n, err := adminapi.ExportHistory(t.Context(), srv.AdminService(), testUsername, network.ID, adminapi.HistoryQuery{Target: "carol"}, "text", 0, &export)
	if err != nil || n != total {
		t.Fatalf("export wrote %d messages, want %d (err %v)", n, total, err)
	}
	lines := strings.Split(strings.TrimSuffix(export.String(), "\n"), "\n")
	for i, line := range lines {
		if want := fmt.Sprintf("line %04d", i); !strings.HasSuffix(line, want) {
			t.Fatalf("export line %d = %q, want %q", i, line, want)
		}
	}
}

func TestHistoryExportTies(t *testing.T) {
	t.Run("db", func(t *testing.T) { testHistoryExportTies(t, msgstore.DriverDB, "") })
	t.Run("fs", func(t *testing.T) { testHistoryExportTies(t, msgstore.DriverFS, t.TempDir()) })
}
