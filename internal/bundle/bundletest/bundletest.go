// Package bundletest encrypts test fixtures with SOPS for a freshly generated
// age key, so tests never need a real key or a real secret.
package bundletest

import (
	"errors"
	"os"
	"testing"

	"filippo.io/age"
	"github.com/getsops/sops/v3"
	"github.com/getsops/sops/v3/aes"
	sopsage "github.com/getsops/sops/v3/age"
	"github.com/getsops/sops/v3/cmd/sops/common"
	"github.com/getsops/sops/v3/config"
	"github.com/getsops/sops/v3/keys"
	sopsyaml "github.com/getsops/sops/v3/stores/yaml"
	"github.com/getsops/sops/v3/version"
)

// UseAgeKey generates an age identity and makes it the only one SOPS sees
// for the rest of the test. It returns the identity.
func UseAgeKey(t *testing.T) *age.X25519Identity {
	t.Helper()
	id, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("SOPS_AGE_KEY", id.String())
	for _, v := range []string{"SOPS_AGE_KEY_FILE", "SOPS_AGE_KEY_CMD", "SOPS_AGE_SSH_PRIVATE_KEY_FILE", "SOPS_AGE_SSH_PRIVATE_KEY_CMD"} {
		t.Setenv(v, "")
		os.Unsetenv(v)
	}

	return id
}

// WriteEncrypted encrypts the plaintext YAML for a new test age key (see
// UseAgeKey) and writes it to path.
func WriteEncrypted(t *testing.T, path string, plain []byte) {
	t.Helper()
	id := UseAgeKey(t)
	enc, err := encryptYAML(plain, id.Recipient().String())
	if err != nil {
		t.Fatalf("sops encrypt: %v", err)
	}
	if err := os.WriteFile(path, enc, 0o600); err != nil {
		t.Fatal(err)
	}
}

func encryptYAML(plain []byte, recipient string) ([]byte, error) {
	store := sopsyaml.NewStore(&config.YAMLStoreConfig{})
	branches, err := store.LoadPlainFile(plain)
	if err != nil {
		return nil, err
	}
	masterKeys, err := sopsage.MasterKeysFromRecipients(recipient)
	if err != nil {
		return nil, err
	}
	group := sops.KeyGroup{}
	for _, k := range masterKeys {
		group = append(group, keys.MasterKey(k))
	}
	tree := sops.Tree{
		Branches: branches,
		Metadata: sops.Metadata{
			KeyGroups:         []sops.KeyGroup{group},
			UnencryptedSuffix: "_unencrypted",
			Version:           version.Version,
		},
	}
	dataKey, errs := tree.GenerateDataKey()
	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	if err := common.EncryptTree(common.EncryptTreeOpts{DataKey: dataKey, Tree: &tree, Cipher: aes.NewCipher()}); err != nil {
		return nil, err
	}

	return store.EmitEncryptedFile(tree)
}
