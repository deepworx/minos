package cli_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fileWriters are the commands that write files, each with the arguments
// that make it write to target.
var fileWriters = map[string]func(root, target string) []string{
	"render": func(root, target string) []string {
		return []string{"render", "--root", root, "--out", target}
	},
	"talosconfig": func(root, target string) []string {
		return []string{"talosconfig", "fx", "--root", root, "--out", filepath.Join(target, "talosconfig")}
	},
	"install-copies": func(root, target string) []string {
		return []string{"install-copies", "--root", root, "--dir", target}
	},
}

func TestWritingOutsideTheRenderDirNeedsConfirmation(t *testing.T) {
	for name, args := range fileWriters {
		t.Run(name, func(t *testing.T) {
			root := writeRoot(t)
			targets := map[string]string{
				"outside the repo":                  filepath.Join(t.TempDir(), "out"),
				"inside the repo, not in rendered/": filepath.Join(root, "out"),
			}
			for where, target := range targets {
				out, err := runWithInput(t, "n\n", args(root, target)...)
				if err == nil {
					t.Errorf("%s: want an error when the operator declines", where)
				}
				if !strings.Contains(out, target) || !strings.Contains(out, "[y/N]") {
					t.Errorf("%s: prompt does not name the target:\n%s", where, out)
				}
				if got := dirEntries(t, target); len(got) != 0 {
					t.Errorf("%s: declined, yet wrote %v", where, got)
				}

				if out, err := runWithInput(t, "y\n", args(root, target)...); err != nil {
					t.Fatalf("%s: confirmed: %v\n%s", where, err, out)
				}
				if got := dirEntries(t, target); len(got) == 0 {
					t.Errorf("%s: confirmed, yet nothing written", where)
				}
			}
		})
	}
}

func TestYesWritesOutsideTheRenderDirWithoutAsking(t *testing.T) {
	for name, args := range fileWriters {
		t.Run(name, func(t *testing.T) {
			root := writeRoot(t)
			target := filepath.Join(t.TempDir(), "out")

			out, err := runWithInput(t, "", append(args(root, target), "--yes")...)
			if err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			if strings.Contains(out, "[y/N]") {
				t.Errorf("asked despite --yes:\n%s", out)
			}
			if got := dirEntries(t, target); len(got) == 0 {
				t.Error("nothing written")
			}
		})
	}
}

func TestWritingInsideTheRenderDirNeedsNoConfirmation(t *testing.T) {
	for name, args := range fileWriters {
		t.Run(name, func(t *testing.T) {
			root := writeRoot(t)
			target := filepath.Join(root, "rendered", "sub")

			out, err := runWithInput(t, "", args(root, target)...)
			if err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			if strings.Contains(out, "[y/N]") {
				t.Errorf("asked inside rendered/:\n%s", out)
			}
			if got := dirEntries(t, target); len(got) == 0 {
				t.Error("nothing written")
			}
		})
	}
}

func TestRenderDirLookalikeNeedsConfirmation(t *testing.T) {
	root := writeRoot(t)
	target := filepath.Join(root, "rendered-other")

	if _, err := runWithInput(t, "", "render", "--root", root, "--out", target); err == nil {
		t.Fatal("want a refusal for a directory that only looks like rendered/")
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Errorf("wrote to %s", target)
	}
}
