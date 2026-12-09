package totp

import (
	"testing"
	"time"
)

func TestRFC6238Profile(t *testing.T) {
	secret := encoding.EncodeToString([]byte("12345678901234567890"))
	for _, test := range []struct {
		unix int64
		code string
	}{
		{59, "287082"},
		{1111111109, "081804"},
		{1111111111, "050471"},
		{1234567890, "005924"},
		{2000000000, "279037"},
	} {
		now := time.Unix(test.unix, 0)
		step, ok := Verify(secret, test.code, now, -1)
		if !ok || step != test.unix/30 {
			t.Fatalf("Verify at %d = %d, %t", test.unix, step, ok)
		}
		if _, ok := Verify(secret, test.code, now, step); ok {
			t.Fatalf("replayed code at %d accepted", test.unix)
		}
	}
}
