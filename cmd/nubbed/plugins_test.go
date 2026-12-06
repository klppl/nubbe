package main

import (
	"io"
	"log/slog"
	"slices"
	"strings"
	"testing"

	"github.com/klppl/nubbe/plugin"
)

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func TestInitPluginsHighlightRegistered(t *testing.T) {
	if !slices.Contains(plugin.Registered(), "highlight") {
		t.Fatalf("expected highlight plugin to be registered, got %v", plugin.Registered())
	}

	mgr, err := initPlugins(nil, discardLogger())
	if err != nil {
		t.Fatalf("initPlugins(nil): %v", err)
	}
	if mgr != nil {
		t.Fatalf("expected nil manager when no plugins configured")
	}

	mgr, err = initPlugins([]plugin.PluginConfig{
		{
			Name:   "highlight",
			Config: map[string][]string{"keyword": {"alert"}},
		},
	}, discardLogger())
	if err != nil {
		t.Fatalf("initPlugins(highlight): %v", err)
	}
	if !slices.Equal(mgr.Plugins(), []string{"highlight"}) {
		t.Fatalf("mgr.Plugins() = %v, want [highlight]", mgr.Plugins())
	}
}

func TestInitPluginsUnknownListsAvailable(t *testing.T) {
	_, err := initPlugins([]plugin.PluginConfig{{Name: "does-not-exist"}}, discardLogger())
	if err == nil {
		t.Fatal("expected error for unknown plugin")
	}
	if !strings.Contains(err.Error(), "does-not-exist") || !strings.Contains(err.Error(), "highlight") {
		t.Errorf("error %q should mention unknown plugin and available plugins", err.Error())
	}
}

func TestPluginConfigsEqual(t *testing.T) {
	a := []plugin.PluginConfig{
		{Name: "highlight", Config: map[string][]string{"keyword": {"alert", "prod"}}},
		{Name: "bare"},
	}
	b := []plugin.PluginConfig{
		{Name: "highlight", Config: map[string][]string{"keyword": {"alert", "prod"}}},
		{Name: "bare", Config: map[string][]string{}},
	}
	if !pluginConfigsEqual(a, b) {
		t.Error("expected equivalent plugin configs to compare equal")
	}

	// Reordering changes dispatch order, so not equal.
	c := []plugin.PluginConfig{b[1], b[0]}
	if pluginConfigsEqual(a, c) {
		t.Error("expected reordered plugin configs to compare unequal")
	}

	// Changing a value is not equal.
	d := []plugin.PluginConfig{
		{Name: "highlight", Config: map[string][]string{"keyword": {"alert"}}},
		{Name: "bare"},
	}
	if pluginConfigsEqual(a, d) {
		t.Error("expected modified plugin config to compare unequal")
	}
}
