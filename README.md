# minos

minos manages the machine configs and upgrades of [Talos Linux](https://www.talos.dev) clusters. It is a single binary that

- renders the machine config of every node from a declared state tree in git, and
- rolls out configs, Talos upgrades and Kubernetes upgrades. Configs and Talos upgrades go one node at a time: minos drains a node before it reboots it and waits until node and cluster are healthy before it moves on.

It needs no talosconfig and no kubeconfig: it derives its credentials in memory from the cluster's Talos secrets bundle.

What minos is not:

- **Not a provisioning or bootstrap tool.** It works on running clusters. For a new one, install the rendered configs with `talosctl apply-config --insecure` and run `talosctl bootstrap`.
- **Not a secrets generator.** You bring a bundle from `talosctl gen secrets`.
- **Not a manager for anything above Talos and Kubernetes**, such as your apps.
- **Not compatible with the talhelper or topf formats.** The state has its own schema.
- **Not a CI deployment tool.** An operator runs the rollouts and watches them.

The state layout is inspired by [topf](https://github.com/postfinance/topf), and some render transforms are borrowed from [talhelper](https://github.com/budimanjojo/talhelper) under BSD-3-Clause; [ADR 0001](docs/adr/0001-own-talos-config-tool.md) explains why minos exists.

Documentation:

- [docs/state.md](docs/state.md): the state tree, patches, templates, the secrets bundle, `render`, `diff` and `install-copies`
- [docs/rollout.md](docs/rollout.md): `plan`, `apply`, `upgrade`, `upgrade-k8s` and `talosconfig`, and how to recover a stopped rollout
- `minos <command> --help`: all flags

## Install

1. Homebrew:

   ```sh
   brew install deepworx/tap/minos
   ```

2. An archive from the [releases](https://github.com/deepworx/minos/releases). Download the archive for your platform and `minos_<version>_checksums.txt` into one directory and check the archive before you unpack it:

   ```sh
   sha256sum --check --ignore-missing minos_<version>_checksums.txt        # Linux
   shasum -a 256 --check --ignore-missing minos_<version>_checksums.txt    # macOS
   ```

   Once build attestations are enabled for the releases, you can also check where an archive was built:

   ```sh
   gh attestation verify <archive> --repo deepworx/minos
   ```

   The macOS binaries are not signed. If Gatekeeper blocks minos, remove the quarantine attribute:

   ```sh
   xattr -d com.apple.quarantine <path to minos>
   ```

3. [mise](https://mise.jdx.dev):

   ```sh
   mise use github:deepworx/minos
   ```

4. Go:

   ```sh
   go install github.com/deepworx/minos/cmd/minos@latest
   ```

## Quickstart

Render the example cluster in [examples/basic](examples/basic) with a throwaway secrets bundle. This needs [talosctl](https://docs.siderolabs.com/talos/v1.14/getting-started/talosctl) and touches no cluster:

```sh
git clone https://github.com/deepworx/minos.git
cd minos
talosctl gen secrets -o examples/basic/secrets.yaml
minos render --root examples/basic --secrets-plaintext examples/basic/secrets.yaml
```

The configs of both nodes are now in `examples/basic/rendered/prod/`. Change a patch below `examples/basic/cluster/prod/patches/` and render again to see its effect. Clean up with:

```sh
rm -r examples/basic/rendered examples/basic/secrets.yaml
```

For your own cluster, copy `examples/basic` into a new git repository, adapt it and [create an encrypted secrets bundle](docs/state.md#secrets-bundle). minos then reads the bundle from the state, and you never need `--secrets-plaintext`.

## Secrets

- **At rest:** each cluster's bundle is a plain Talos secrets bundle, encrypted with [SOPS](https://getsops.io) as `talsecret.sops.yaml`. minos decrypts it in-process and never writes it to disk. Any SOPS key source works; age is the one the tests cover.
- **No plaintext fallback:** minos refuses a `talsecret.sops.yaml` that is not encrypted. `render --secrets-plaintext` is only for CI and tests with a throwaway bundle.
- **Credentials:** minos derives a Talos admin cert from the bundle for each run and keeps it in memory, like the kubeconfig it fetches through the Talos API. Only `minos talosconfig` writes a cert to disk, and that one expires after 8 hours.
- **Output:** rendered configs and talosconfigs carry secrets. minos writes them as 0600 files in 0700 directories below `<root>/rendered`, and asks before it writes anywhere else unless you pass `--yes`.
- **Diffs:** the diff `minos plan` shows comes from the node. When a secret changes, it can show the value in clear text.

Recommended `.gitignore` for a state repository, as in the example:

```gitignore
rendered/
talosconfig
secrets.yaml
talsecret.yaml
```

## Typical workflow

Run the commands from the root of the state repository, or pass `--root`. The cluster is called `prod` here.

1. Change the state in a pull request and merge it.
2. Take an etcd snapshot. It holds all cluster data, so store it outside the repository:

   ```sh
   minos talosconfig prod
   talosctl --talosconfig rendered/prod/talosconfig -n <control plane address> etcd snapshot <file>
   ```

3. Check what would change and which nodes would reboot:

   ```sh
   minos plan prod
   ```

4. Roll out the configs:

   ```sh
   minos apply prod
   ```

5. If the Talos version or the schematic changed, upgrade Talos:

   ```sh
   minos upgrade prod
   ```

   A new Talos minor version can need the other order, `upgrade` before `apply`. From 1.13 to 1.14 it always does: see [Upgrade](docs/rollout.md#upgrade).

6. If `kubernetesVersion` changed, upgrade Kubernetes. Give it a pull request of its own, because `apply` refuses configs that change the Kubernetes version:

   ```sh
   minos upgrade-k8s prod --dry-run
   minos upgrade-k8s prod
   ```

## Stability

- Before 1.0, any minor release can break the CLI or the state schema. The release notes call out every breaking change.
- `talosVersion` in the state selects the Talos config contract. minos supports 1.11 to 1.14 and refuses anything else. A new Talos minor needs a new minos release.
- Configs are validated for the `metal` platform only.

## Development

```sh
mise install
go test ./...
go build ./cmd/minos
```

## License

[Apache-2.0](LICENSE). Each release archive also carries the licenses of the modules it links, in `third_party/`.
