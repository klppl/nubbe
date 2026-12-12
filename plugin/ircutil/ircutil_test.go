package ircutil

import (
	"slices"
	"testing"
)

func TestFold(t *testing.T) {
	input := "Ä[A]\\~\xff\xfe"
	if got := Fold(input); got != "Ä{a}|^\xff\xfe" {
		t.Errorf("Fold = %q", got)
	}
	if got := FoldUTF8(input); got != "Ä{a}|^\ufffd\ufffd" {
		t.Errorf("FoldUTF8 = %q", got)
	}
}

func TestGlobMatch(t *testing.T) {
	for _, tt := range []struct {
		pattern, input string
		want           bool
	}{
		{"#*-?", "#prod-a", true},
		{"#*-?", "#prod-å", false},
		{"a**b", "ab", true},
		{"*", "", true},
		{"a", "ab", false},
	} {
		if got := GlobMatch(tt.pattern, tt.input); got != tt.want {
			t.Errorf("GlobMatch(%q, %q) = %t", tt.pattern, tt.input, got)
		}
	}
}

func TestChannelTarget(t *testing.T) {
	for _, tt := range []struct{ target, types, status, want string }{
		{"@+#ops", "", "@+", "#ops"},
		{"+local", "", "", "+local"},
		{"@#ops", "", "", ""},
		{"@+", "", "@+", ""},
		{"!local", "#&", "", ""},
	} {
		if got, ok := ChannelTarget(tt.target, tt.types, tt.status); got != tt.want || ok != (tt.want != "") {
			t.Errorf("ChannelTarget(%q, %q, %q) = %q, %t", tt.target, tt.types, tt.status, got, ok)
		}
	}
}

func TestTextHelpers(t *testing.T) {
	if got := SplitList(" one \r\n\n two \n"); !slices.Equal(got, []string{"one", "two"}) {
		t.Errorf("SplitList = %q", got)
	}
	if text, action, ok := ParseCTCP("\x01ACTION waves\x01"); text != "waves" || !action || !ok {
		t.Errorf("ParseCTCP ACTION = %q, %t, %t", text, action, ok)
	}
	if _, _, ok := ParseCTCP("\x01VERSION\x01"); ok {
		t.Error("ParseCTCP accepted VERSION as text")
	}
	if got := StripFormat("\x02a\x0312,03b\x0f"); got != "ab" {
		t.Errorf("StripFormat = %q", got)
	}
	if !ContainsWordFold("Deploy ÉCHO!", "écho") || ContainsWordFold("deploy_1", "deploy") {
		t.Error("incorrect word boundary")
	}
}
