package webadmin_test

import (
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"regexp"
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

// TestHistoryPagingTies follows the Older links through messages that all
// share one timestamp: none may be skipped or repeated.
func TestHistoryPagingTies(t *testing.T) {
	env := newTestEnv(t, webadmin.Options{})
	netID := aliceNetworkID(t, env)
	same := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	const total = 250
	for i := range total {
		env.svc.AddHistory("alice", netID, adminapi.HistoryMessage{
			Time: same, Command: "PRIVMSG", From: "bob", Target: "#go", Text: fmt.Sprintf("tie %03d", i),
		})
	}
	sess, _ := env.login(t, "/", "alice", "alicepass")
	olderRE := regexp.MustCompile(`href="([^"]*cursor=[^"]*)"[^>]*>Older<`)
	lineRE := regexp.MustCompile(`tie \d{3}`)
	seen := map[string]bool{}
	url := fmt.Sprintf("/users/alice/networks/%d/history?target=%%23go", netID)
	for pages := 0; url != ""; pages++ {
		if pages > 10 {
			t.Fatal("paging does not end")
		}
		body := env.get(sess, url).Body.String()
		for _, line := range lineRE.FindAllString(body, -1) {
			if seen[line] {
				t.Fatalf("%q shown twice", line)
			}
			seen[line] = true
		}
		url = ""
		if m := olderRE.FindStringSubmatch(body); m != nil {
			url = html.UnescapeString(m[1])
		}
	}
	if len(seen) != total {
		t.Fatalf("saw %d messages, want %d", len(seen), total)
	}
}
