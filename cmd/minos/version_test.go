package main

import (
	"runtime/debug"
	"testing"
)

func TestResolveVersion(t *testing.T) {
	build := func(version string, settings ...debug.BuildSetting) *debug.BuildInfo {
		return &debug.BuildInfo{Main: debug.Module{Version: version}, Settings: settings}
	}
	vcs := debug.BuildSetting{Key: "vcs.revision", Value: "0123456789abcdef0123456789abcdef01234567"}
	tests := map[string]struct {
		linked string
		info   *debug.BuildInfo
		want   string
	}{
		"release build":                    {"0.3.0", build("v0.0.0-20260102030405-0123456789ab", vcs), "0.3.0"},
		"go install of a tag":              {"dev", build("v0.3.0"), "v0.3.0"},
		"go install of a branch":           {"dev", build("v0.3.1-0.20260102030405-0123456789ab"), "v0.3.1-0.20260102030405-0123456789ab"},
		"checkout":                         {"dev", build("v0.0.0-20260102030405-0123456789ab", vcs), "dev"},
		"checkout of a tag":                {"dev", build("v0.3.0", vcs), "dev"},
		"checkout without a VCS stamp":     {"dev", build("(devel)"), "dev"},
		"build info without a version":     {"dev", build(""), "dev"},
		"binary without build information": {"dev", nil, "dev"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if got := resolveVersion(tt.linked, tt.info); got != tt.want {
				t.Errorf("version %q, want %q", got, tt.want)
			}
		})
	}
}
