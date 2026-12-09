package httpapi_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/adminapi/memory"
)

func TestInspectTrafficStream(t *testing.T) {
	svc := memory.New(memory.Options{BcryptCost: bcrypt.MinCost})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if _, err := svc.CreateUser(ctx, "alice", adminapi.UserParams{Password: strPtr("pw")}); err != nil {
		t.Fatal(err)
	}
	_, client := startUnixServer(t, svc, nil)

	if _, err := client.InspectTraffic(ctx, "nobody", 0); !errors.Is(err, adminapi.ErrNotFound) {
		t.Fatalf("unknown user: %v", err)
	}
	lines, err := client.InspectTraffic(ctx, "alice", 0)
	if err != nil {
		t.Fatal(err)
	}
	want := adminapi.TrafficLine{Time: time.Now().UTC().Truncate(time.Millisecond), Side: "downstream", Conn: 3, Dir: "in", Line: "PASS <redacted>"}
	// The server registers the inspector before answering.
	deadline := time.Now().Add(5 * time.Second)
	for svc.PublishTraffic("alice", want) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("inspector never registered")
		}
		time.Sleep(10 * time.Millisecond)
	}
	select {
	case got := <-lines:
		if !got.Time.Equal(want.Time) || got.Line != want.Line || got.Conn != 3 || got.Dir != "in" {
			t.Fatalf("got %+v", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no line")
	}
	cancel()
	for range lines {
	}
}
