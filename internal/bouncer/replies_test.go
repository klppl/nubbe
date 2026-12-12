package bouncer

import (
	"testing"

	"gopkg.in/irc.v4"
)

func TestStandardReplies(t *testing.T) {
	dc := &downstreamConn{}
	dc.nick = "alice"
	tests := []struct {
		got  *irc.Message
		want string
	}{
		{failReply("METADATA", "KEY_INVALID", "k", "Invalid key"), "FAIL METADATA KEY_INVALID k :Invalid key"},
		{standardReply(replyWarn, "REHASH", "CONFIG_WARNING", "Config warning"), "WARN REHASH CONFIG_WARNING :Config warning"},
		{noteReply("WEBPUSH", "REGISTERED", "Push notifications enabled"), "NOTE WEBPUSH REGISTERED :Push notifications enabled"},
		{withTags(failReply("METADATA", "VALUE_INVALID", "Invalid value"), irc.Tags{"batch": "1"}), "@batch=1 FAIL METADATA VALUE_INVALID :Invalid value"},
		{withTags(failReply("BATCH", "x"), nil), "FAIL BATCH x"},
		{dc.saslFail("Response too long"), "904 alice :Response too long"},
	}
	for _, tt := range tests {
		if got := tt.got.String(); got != tt.want {
			t.Errorf("got %q, want %q", got, tt.want)
		}
	}
}
