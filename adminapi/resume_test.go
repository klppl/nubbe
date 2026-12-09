package adminapi

import (
	"testing"
	"time"
)

func TestConnectInfoSummary(t *testing.T) {
	at := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	for _, tt := range []struct {
		info *ConnectInfo
		want string
	}{
		{nil, ""},
		{&ConnectInfo{At: at}, "direct connection"},
		{&ConnectInfo{At: at, Engine: true}, "new connection through nubbe-engine"},
		{&ConnectInfo{At: at, Engine: true, Gap: true, Recovered: 3},
			"new connection through nubbe-engine after it lost the previous one, 3 saved messages recovered, later messages may have been missed"},
		{&ConnectInfo{At: at, Engine: true, Resumed: true, Replayed: 1}, "resumed through nubbe-engine, 1 buffered line replayed"},
		{&ConnectInfo{At: at, Engine: true, Resumed: true, Replayed: 42, DetachedAt: at.Add(-90 * time.Second)},
			"resumed through nubbe-engine after 1m30s, 42 buffered lines replayed"},
		{&ConnectInfo{At: at, Engine: true, Resumed: true, Gap: true},
			"resumed through nubbe-engine, buffer overflowed: messages may have been missed"},
	} {
		if got := tt.info.Summary(); got != tt.want {
			t.Errorf("Summary(%+v) = %q, want %q", tt.info, got, tt.want)
		}
	}
}
