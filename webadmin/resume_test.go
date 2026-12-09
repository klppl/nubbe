package webadmin_test

import (
	"strings"
	"testing"
	"time"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/webadmin"
)

func TestNetworksShowResume(t *testing.T) {
	env := newTestEnv(t, webadmin.Options{})
	netID := aliceNetworkID(t, env)
	info := &adminapi.ConnectInfo{At: time.Now(), Engine: true, Resumed: true, Gap: true}
	if err := env.svc.SetNetworkLastConnect("alice", netID, info); err != nil {
		t.Fatal(err)
	}
	sess, _ := env.login(t, "/", "alice", "alicepass")
	body := env.get(sess, "/users/alice/networks").Body.String()
	if !strings.Contains(body, "resumed through nubbe-engine") || !strings.Contains(body, "messages may have been missed") {
		t.Errorf("networks page lacks the resume summary:\n%s", body)
	}

	// A direct connection says nothing
	if err := env.svc.SetNetworkLastConnect("alice", netID, &adminapi.ConnectInfo{At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if body := env.get(sess, "/users/alice/networks").Body.String(); strings.Contains(body, "nubbe-engine") || strings.Contains(body, "direct connection") {
		t.Errorf("networks page shows a direct connection summary")
	}
}
