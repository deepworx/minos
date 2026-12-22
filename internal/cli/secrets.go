package cli

import (
	"fmt"
	"os"

	"github.com/siderolabs/talos/pkg/machinery/config/generate/secrets"
	"github.com/spf13/cobra"

	"github.com/deepworx/minos/internal/bundle"
	"github.com/deepworx/minos/internal/state"
)

func addSecretsPlaintextFlag(cmd *cobra.Command, path *string) {
	cmd.Flags().StringVar(path, "secrets-plaintext", "",
		"use this plaintext secrets bundle for every cluster instead of the SOPS-encrypted "+state.SecretsFile+
			" (CI and tests with a throwaway bundle only)")
}

// loadBundle returns the cluster's decrypted bundle, or the plaintext bundle
// at plaintextPath when one is given explicitly.
func loadBundle(c *state.Cluster, plaintextPath string) (*secrets.Bundle, error) {
	if plaintextPath == "" {
		return bundle.Load(c.SecretsPath())
	}
	plain, err := os.ReadFile(plaintextPath)
	if err != nil {
		return nil, err
	}
	b, err := bundle.Parse(plain)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", plaintextPath, err)
	}

	return b, nil
}
