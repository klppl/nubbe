package xirc

import (
	"strings"
	"testing"
)

func TestCaseMapping(t *testing.T) {
	tests := []struct {
		cm         CaseMapping
		in, folded string
	}{
		{CaseMappingASCII, "", ""},
		{CaseMappingASCII, "#chan", "#chan"},
		{CaseMappingASCII, "#Chan", "#chan"},
		{CaseMappingASCII, "NICK{}|~", "nick{}|~"},
		{CaseMappingRFC1459, "NICK{}\\~", "nick[]|^"},
		{CaseMappingRFC1459, "nick[]|^", "nick[]|^"},
		{CaseMappingRFC1459, "abc~", "abc^"},
		{CaseMappingRFC1459Strict, "NICK{}\\~", "nick[]|~"},
		{CaseMappingRFC1459Strict, "ünï{CODE}", "ünï[code]"},
	}
	for _, tt := range tests {
		if got := tt.cm(tt.in); got != tt.folded {
			t.Errorf("casemap(%q) = %q, want %q", tt.in, got, tt.folded)
		}
	}
}

func TestCaseMappingNoAlloc(t *testing.T) {
	name := strings.Repeat("#already-folded", 4)
	for _, cm := range []CaseMapping{CaseMappingASCII, CaseMappingRFC1459, CaseMappingRFC1459Strict} {
		if n := testing.AllocsPerRun(100, func() { _ = cm(name) }); n != 0 {
			t.Errorf("folding a folded name allocates %v times", n)
		}
	}
}

func BenchmarkCaseMappingRFC1459(b *testing.B) {
	for _, name := range []string{"#already-folded", "#Mixed-Case{Name}"} {
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				_ = CaseMappingRFC1459(name)
			}
		})
	}
}
