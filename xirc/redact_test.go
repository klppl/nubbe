package xirc

import "testing"

func TestRedactLine(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"MODE %nick% +i", "MODE %nick% +i"},
		{"PASS hunter2", "PASS <redacted>"},
		{"OPER alice secretpass", "OPER <redacted> <redacted>"},
		{"PRIVMSG NickServ :IDENTIFY alice hunter2", "PRIVMSG NickServ :IDENTIFY <redacted>"},
		{"PRIVMSG AuthServ :AUTH alice hunter2", "PRIVMSG AuthServ :AUTH <redacted>"},
		{"NS IDENTIFY hunter2", "NS IDENTIFY <redacted>"},
		{"NICKSERV :IDENTIFY alice hunter2", "NICKSERV :IDENTIFY <redacted>"},
		{"@bad ", "<redacted>"},
	}
	for _, tc := range cases {
		if got := RedactLine(tc.in); got != tc.want {
			t.Errorf("RedactLine(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
