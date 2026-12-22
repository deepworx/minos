// Package bundle reads the Talos secrets bundle of a cluster.
//
// Decryption is separate from parsing so that callers (CI, tests) can feed a
// throwaway bundle into the render without any SOPS key.
package bundle

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/getsops/sops/v3"
	"github.com/getsops/sops/v3/decrypt"
	coreconfig "github.com/siderolabs/talos/pkg/machinery/config"
	"github.com/siderolabs/talos/pkg/machinery/config/generate/secrets"
	"go.yaml.in/yaml/v4"
)

// Decrypt reads a SOPS-encrypted YAML file and returns its plaintext.
// Age identities come from the usual SOPS sources (SOPS_AGE_KEY,
// SOPS_AGE_KEY_FILE, the default keys.txt). A plaintext file is an error.
func Decrypt(path string) ([]byte, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	plain, err := decrypt.Data(raw, "yaml")
	switch {
	case errors.Is(err, sops.MetadataNotFound):
		return nil, fmt.Errorf("%s is not SOPS-encrypted; refusing plaintext secrets", path)
	case err != nil:
		return nil, fmt.Errorf("decrypt %s: %w", path, err)
	}

	return plain, nil
}

// Parse decodes a plaintext Talos secrets bundle strictly.
func Parse(plain []byte) (*secrets.Bundle, error) {
	var b *secrets.Bundle
	dec := yaml.NewDecoder(bytes.NewReader(plain))
	dec.KnownFields(true)
	if err := dec.Decode(&b); err != nil {
		return nil, fmt.Errorf("decode secrets bundle: %w", err)
	}
	if b == nil {
		return nil, errors.New("decode secrets bundle: empty document")
	}
	b.Clock = secrets.NewClock()
	if err := b.Validate(coreconfig.TalosVersionCurrent); err != nil {
		return nil, fmt.Errorf("invalid secrets bundle: %w", err)
	}

	return b, nil
}

// Load decrypts and parses the secrets bundle at path.
func Load(path string) (*secrets.Bundle, error) {
	plain, err := Decrypt(path)
	if err != nil {
		return nil, err
	}

	return Parse(plain)
}

// NewThrowaway generates a fresh bundle for renders that must not see real
// secrets (CI, tests).
func NewThrowaway() (*secrets.Bundle, error) {
	return secrets.NewBundle(secrets.NewFixedClock(time.Now()), coreconfig.TalosVersion1_13)
}
