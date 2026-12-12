package bouncer

import (
	"testing"

	"github.com/klppl/nubbe/database"
)

func TestCheckArgCount(t *testing.T) {
	tests := []struct {
		args  []string
		n     int
		names []string
		want  string
	}{
		{nil, 0, nil, ""},
		{[]string{"a"}, 1, nil, ""},
		{[]string{"x", "y"}, 0, nil, "unexpected argument: x"},
		{nil, 1, nil, "expected exactly one argument"},
		{[]string{"a"}, 2, []string{"the username", "the password"}, "expected exactly two arguments: the username and the password"},
		{nil, 3, []string{"a", "b", "c"}, "expected exactly three arguments: a, b and c"},
		{nil, 7, nil, "expected exactly 7 arguments"},
	}
	for _, tt := range tests {
		err := checkArgCount(tt.args, tt.n, tt.names...)
		got := ""
		if err != nil {
			got = err.Error()
		}
		if got != tt.want {
			t.Errorf("checkArgCount(%q, %d) = %q, want %q", tt.args, tt.n, got, tt.want)
		}
	}
}

func TestSelectNetworkFlagSet(t *testing.T) {
	bound := &network{Network: database.Network{ID: 1, Name: "bound"}}
	other := &network{Network: database.Network{ID: 2, Name: "other"}}
	u := &user{networks: []*network{bound, other}}
	ctx := &serviceContext{user: u, network: bound}

	tests := []struct {
		params  []string
		nargs   int
		want    *network
		wantErr string
	}{
		{nil, 0, bound, ""},
		{[]string{"-network", "other"}, 0, other, ""},
		{[]string{"-network", "other", "a", "b"}, 2, other, ""},
		{[]string{"-network", "nope"}, 0, nil, `unknown network "nope"`},
		{[]string{"extra"}, 0, nil, "unexpected argument: extra"},
		{[]string{"a", "b", "c"}, anyArgs, bound, ""},
		{[]string{"-bogus"}, 0, nil, "flag provided but not defined: -bogus"},
	}
	for _, tt := range tests {
		got, err := newSelectNetworkFlagSet().parseNetwork(ctx, tt.params, tt.nargs)
		if tt.wantErr != "" {
			if err == nil || err.Error() != tt.wantErr {
				t.Errorf("parseNetwork(%q) error = %v, want %q", tt.params, err, tt.wantErr)
			}
			continue
		}
		if err != nil || got != tt.want {
			t.Errorf("parseNetwork(%q) = %v, %v; want %v", tt.params, got, err, tt.want.Name)
		}
	}

	if _, err := newSelectNetworkFlagSet().parseNetwork(&serviceContext{user: u}, nil, 0); err == nil || err.Error() != "no network selected, -network is required" {
		t.Errorf("no bound network: %v", err)
	}
}
