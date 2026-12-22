package render

import (
	"os"
	"path/filepath"
)

// Write writes each config to dir/<hostname>.yaml. Rendered configs carry
// secrets, so dir is owner-only (0700) and every file 0600, also when they
// already existed with looser permissions.
func Write(dir string, cfgs []NodeConfig) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return err
	}

	return writeFiles(dir, cfgs, func(c NodeConfig) string { return c.Node.Hostname })
}

// WriteInstallCopies writes each config to dir/<machine-UUID>.yaml, the name
// a machine's config is looked up by at install time. Every file is 0600,
// also when it already existed with looser permissions. A missing dir is
// created owner-only; an existing one keeps its mode, since the operator
// owns it.
func WriteInstallCopies(dir string, cfgs []NodeConfig) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}

	return writeFiles(dir, cfgs, func(c NodeConfig) string { return c.Node.MachineUUID })
}

func writeFiles(dir string, cfgs []NodeConfig, name func(NodeConfig) string) error {
	for _, c := range cfgs {
		path := filepath.Join(dir, name(c)+".yaml")
		if err := os.WriteFile(path, c.Bytes, 0o600); err != nil {
			return err
		}
		if err := os.Chmod(path, 0o600); err != nil {
			return err
		}
	}

	return nil
}
