package webadmin_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/webadmin"
)

func TestHistoryBrowseSearchExport(t *testing.T) {
	env := newTestEnv(t, webadmin.Options{})
	netID := aliceNetworkID(t, env)
	start := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	var msgs []adminapi.HistoryMessage
	for i := range 150 {
		msgs = append(msgs, adminapi.HistoryMessage{
			Time: start.Add(time.Duration(i) * time.Minute), Command: "PRIVMSG",
			From: "bob", Target: "#go", Text: fmt.Sprintf("line %d", i),
		})
	}
	msgs = append(msgs, adminapi.HistoryMessage{Time: start.Add(time.Hour), Command: "NOTICE", From: "carol", Target: "dave", Text: "<script>needle</script>"})
	env.svc.AddHistory("alice", netID, msgs...)

	base := fmt.Sprintf("/users/alice/networks/%d/history", netID)
	sess, _ := env.login(t, "/", "alice", "alicepass")

	if rec := env.get(sess, "/users/alice/networks"); !strings.Contains(rec.Body.String(), `href="`+base+`"`) {
		t.Errorf("networks list does not link to history")
	}

	rec := env.get(sess, base)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "?target=%23go") {
		t.Fatalf("history index = %d, missing target link: %s", rec.Code, rec.Body.String())
	}

	// Browse: newest page first, with a link to older messages.
	rec = env.get(sess, base+"?target=%23go")
	body := rec.Body.String()
	if !strings.Contains(body, "line 149") || strings.Contains(body, "line 49<") || !strings.Contains(body, "Older") {
		t.Fatalf("browse page wrong: %s", body)
	}
	before := start.Add(50 * time.Minute).Format(time.RFC3339Nano)
	rec = env.get(sess, base+"?target=%23go&before="+before)
	body = rec.Body.String()
	if !strings.Contains(body, "line 49<") || strings.Contains(body, "line 50<") || strings.Contains(body, `>Older<`) {
		t.Fatalf("older page wrong: %s", body)
	}

	// Search across targets, escaped.
	rec = env.get(sess, base+"?text=needle")
	body = rec.Body.String()
	if !strings.Contains(body, "&lt;script&gt;needle") || strings.Contains(body, "line 1<") {
		t.Fatalf("search wrong: %s", body)
	}

	// Export.
	rec = env.get(sess, base+"/export?target=%23go&format=text")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Content-Disposition"), "attachment") {
		t.Fatalf("export = %d %v", rec.Code, rec.Header())
	}
	lines := strings.Split(strings.TrimSpace(rec.Body.String()), "\n")
	if len(lines) != 150 || lines[0] != "[2026-12-01 10:00:00] <bob> line 0" {
		t.Fatalf("text export: %d lines, first %q", len(lines), lines[0])
	}
	rec = env.get(sess, base+"/export?target=%23go&format=json")
	var got []adminapi.HistoryMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || len(got) != 150 || got[149].Text != "line 149" {
		t.Fatalf("json export: %d, %v", len(got), err)
	}
}

func TestHistoryIsPrivate(t *testing.T) {
	env := newTestEnv(t, webadmin.Options{})
	netID := aliceNetworkID(t, env)
	sess, _ := env.login(t, "/", "admin", "adminpass")
	base := fmt.Sprintf("/users/alice/networks/%d/history", netID)
	for _, path := range []string{base, base + "/export?target=%23go"} {
		if rec := env.get(sess, path); rec.Code != http.StatusForbidden {
			t.Errorf("admin GET %s = %d, want 403", path, rec.Code)
		}
	}
	if rec := env.get(sess, "/users/alice/networks"); strings.Contains(rec.Body.String(), base) {
		t.Errorf("admin sees a history link for another user")
	}
}
