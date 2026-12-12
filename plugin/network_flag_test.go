package plugin_test

import (
	"slices"
	"testing"

	"github.com/klppl/nubbe/plugin"
	"github.com/klppl/nubbe/plugin/plugintest"
)

func TestNetworkFlags(t *testing.T) {
	env := plugintest.New(t, func() plugin.Plugin { return &settingsPlugin{} }, nil)
	env.Backend.NetworkNames["alice"] = []string{"libera", "oftc"}
	cc := &plugin.CommandContext{User: "alice", Network: "libera", Host: env.Host}
	got, rest, err := plugin.NetworkArg(cc, []string{"-n", "oftc", "one"})
	if err != nil || got != "oftc" || !slices.Equal(rest, []string{"one"}) {
		t.Fatalf("leading flag = %q, %q, %v", got, rest, err)
	}
	got, rest, err = plugin.RequiredNetworkFlags(cc, []string{"one", "--network=oftc", "two"})
	if err != nil || got != "oftc" || !slices.Equal(rest, []string{"one", "two"}) {
		t.Fatalf("interspersed flag = %q, %q, %v", got, rest, err)
	}
	for _, args := range [][]string{{"-network"}, {"-n", "missing"}, {"--unknown"}} {
		if _, _, err := plugin.RequiredNetworkFlags(cc, args); err == nil {
			t.Errorf("accepted invalid flags %q", args)
		}
	}
}
