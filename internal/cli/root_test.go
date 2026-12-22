package cli_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/deepworx/minos/internal/cli"
)

func TestVersionFlagPrintsVersionAndTalosMachinery(t *testing.T) {
	var out bytes.Buffer
	cmd := cli.NewRootCommand("v0.1.0")
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"--version"})

	if err := cmd.Execute(); err != nil {
		t.Fatalf("execute: %v", err)
	}

	got := out.String()
	if !strings.HasPrefix(got, "minos v0.1.0\n") {
		t.Errorf("want minos version line, got %q", got)
	}
	if !strings.Contains(got, "talos machinery v1.14.") {
		t.Errorf("want talos machinery 1.14.x, got %q", got)
	}
}
