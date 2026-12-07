package config

import (
	"reflect"
	"strings"
	"testing"
)

func TestReadPluginOptions(t *testing.T) {
	cfg, err := ReadPluginOptions(strings.NewReader("# sample\nkeyword \"needs attention\" urgent\nkeyword 'another phrase' escaped\\ space\n"))
	want := map[string][]string{"keyword": {"needs attention", "urgent", "another phrase", "escaped space"}}
	if err != nil || !reflect.DeepEqual(cfg, want) {
		t.Fatalf("options = %v, %v", cfg, err)
	}
	for _, invalid := range []string{"option {\n}\n", "keyword \"unfinished\n"} {
		if _, err := ReadPluginOptions(strings.NewReader(invalid)); err == nil {
			t.Errorf("accepted invalid syntax %q", invalid)
		}
	}
}
