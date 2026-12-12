package engineproto

import (
	"fmt"
	"strings"

	"golang.org/x/mod/semver"
)

// DisplayVersion describes a version reported by a reachable engine.
func DisplayVersion(version string) string {
	if version == "" {
		return "unknown (0.6 or older)"
	}
	return version
}

// OlderEngineNote advises when two known versions show that the engine is older.
func OlderEngineNote(engine, nubbed string) string {
	engineSemver := "v" + strings.TrimPrefix(engine, "v")
	nubbedSemver := "v" + strings.TrimPrefix(nubbed, "v")
	if semver.IsValid(engineSemver) && semver.IsValid(nubbedSemver) && semver.Compare(engineSemver, nubbedSemver) < 0 {
		return fmt.Sprintf("nubbe-engine %s is older than nubbed %s; it keeps working, update it at your next planned engine restart.", engine, nubbed)
	}
	return ""
}
