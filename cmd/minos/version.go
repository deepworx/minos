package main

import (
	"runtime/debug"
	"slices"
	"strings"
)

// devVersion is the version of a build that is no release.
const devVersion = "dev"

// resolveVersion returns the version a binary reports: the one linked into a
// release build, or the module version of a go install from the module proxy.
// Go stamps a version into builds from a checkout too. Those carry VCS
// settings and stay "dev", so that a hand build never passes for a release.
func resolveVersion(linked string, info *debug.BuildInfo) string {
	if linked != devVersion || info == nil {
		return linked
	}
	fromCheckout := slices.ContainsFunc(info.Settings, func(s debug.BuildSetting) bool { return strings.HasPrefix(s.Key, "vcs.") })
	if fromCheckout || !strings.HasPrefix(info.Main.Version, "v") {
		return devVersion
	}

	return info.Main.Version
}
