package identd

import "testing"

func TestIdentLookupSeparatesLocalAddresses(t *testing.T) {
	s := New()
	remote := "192.0.2.1:6697"
	a, b := "192.0.2.2:30000", "192.0.2.3:30000"
	keyA, _ := newIdentKey(remote, a)
	keyB, _ := newIdentKey(remote, b)
	nat, _ := newIdentKey(remote, "192.0.2.4:30000")
	s.Store(remote, a, "alice")
	s.Store(remote, b, "bob")
	for _, tc := range []struct {
		key  *identKey
		want string
	}{{keyA, "alice"}, {keyB, "bob"}, {nat, ""}} {
		if got := s.lookup(*tc.key); got != tc.want {
			t.Errorf("%+v: got %q, want %q", tc.key, got, tc.want)
		}
	}
	s.Delete(remote, a)
	if got := s.lookup(*nat); got != "bob" {
		t.Errorf("unambiguous NAT lookup got %q, want bob", got)
	}
}
