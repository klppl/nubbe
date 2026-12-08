package engine

import (
	"testing"

	"gopkg.in/irc.v4"
)

func TestTrackerAway(t *testing.T) {
	tr := newTracker()
	if tr.Away == nil || *tr.Away {
		t.Fatalf("new tracker Away = %v, want false", tr.Away)
	}
	for _, tc := range []struct {
		line string
		want bool
	}{
		{":irc 001 me :Welcome", false},
		{":irc 306 me :You have been marked as being away", true},
		{":irc PRIVMSG me :hi", true},
		{":irc 305 me :You are no longer marked as being away", false},
	} {
		msg, err := irc.ParseMessage(tc.line)
		if err != nil {
			t.Fatal(err)
		}
		before := tr.clone()
		tr.track(tc.line, msg)
		if *tr.Away != tc.want {
			t.Errorf("after %q: Away = %v, want %v", tc.line, *tr.Away, tc.want)
		}
		if tc.line[5:8] == "306" && *before.Away {
			t.Errorf("clone taken before %q changed with the tracker", tc.line)
		}
	}
}
