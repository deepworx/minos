# State

minos renders machine configs only from files in the state tree and the secrets bundle. [examples/basic](../examples/basic) is a complete tree without the bundle.

- [Layout](#layout)
- [Patches](#patches)
- [Templates](#templates)
- [Talos contract](#talos-contract)
- [Secrets bundle](#secrets-bundle)
- [Rendering](#rendering)

## Layout

`--root` is the directory that holds `cluster/` (default: the current directory). Every directory below `cluster/` with a `minos.yaml` is a cluster, and its name is the `<cluster>` argument of the commands.

| Path below `cluster/<cluster>/` | Content |
|---|---|
| `minos.yaml` | Nodes and installer type |
| `data.yaml` | Versions, endpoint and networks; also the input of the templates |
| `schematic.yaml` | Image Factory schematic |
| `talsecret.sops.yaml` | Talos secrets bundle, encrypted with SOPS |
| `patches/all/` | Patches for every node |
| `patches/controlplane/`, `patches/worker/` | Patches for one role |
| `patches/nodes/<hostname>/` | Patches for one node |

### minos.yaml

```yaml
nodes:
  - hostname: cp-1
    address: 192.0.2.11
    role: controlplane
    machineUUID: 00000000-0000-0000-0000-000000000011
installer:
  secureBoot: false
```

| Key | Meaning |
|---|---|
| `hostname` | Name of the node. It must equal the Kubernetes node name |
| `address` | IP address of the node's Talos API |
| `role` | `controlplane` or `worker` |
| `machineUUID` | SMBIOS UUID in lower case, unique in the cluster. Only [`install-copies`](#install-copies) uses it |
| `installer.secureBoot` | `true` selects the SecureBoot installer image. Optional, default `false` |

minos rejects unknown keys in this file. It uses the entries to find and name the nodes and does not copy them into the configs: set the hostname and the addresses with a patch in `patches/nodes/<hostname>/`, as the example does.

### data.yaml

| Key | Meaning |
|---|---|
| `clusterName` | Name of the cluster |
| `talosVersion` | Talos version to run, such as `v1.14.8`. It sets the installer image tag and the [Talos contract](#talos-contract) |
| `kubernetesVersion` | Kubernetes version to run, such as `v1.37.1` |
| `clusterEndpoint` | Host name or IP address of the Kubernetes API, without scheme and port. minos uses `https://<clusterEndpoint>:6443` |
| `clusterDomain` | DNS domain of the cluster, such as `cluster.local` |
| `podSubnets`, `serviceSubnets` | Lists of CIDRs |

All of these are required. You can add keys of your own for the [templates](#templates).

### schematic.yaml

The [Image Factory](https://docs.siderolabs.com/talos/v1.14/learn-more/image-factory) schematic lists the system extensions and kernel arguments of the Talos image. minos computes the schematic ID offline and sets the installer image to `factory.talos.dev/metal-installer/<schematic ID>:<talosVersion>`, or `metal-installer-secureboot`. Use `customization: {}` for an image without extensions.

minos does not upload the schematic. The Image Factory builds images only for schematics it knows, so upload each new or changed one before you roll it out:

```sh
curl -X POST --data-binary @cluster/prod/schematic.yaml https://factory.talos.dev/schematics
```

## Patches

Patches are Talos [strategic merge patches](https://docs.siderolabs.com/talos/v1.14/configure-your-talos-cluster/system-configuration/patching): partial machine configs or config documents. JSON patches are refused. A file can hold several documents, and `$patch: delete` removes a document or section.

minos starts from the base config Talos generates for the node's role, sets the installer image and then applies the layers in this order:

1. `patches/all/`
2. `patches/controlplane/` or `patches/worker/`
3. `patches/nodes/<hostname>/`

Later layers win. Within a directory, files apply in the order of their names. A missing directory is an empty layer.

Mistakes fail the render instead of being skipped: an unknown field, an empty patch, a file that ends in neither `.yaml` nor `.yaml.tpl`, or a directory below `patches/nodes/` without a node of that name.

## Templates

A patch that ends in `.yaml.tpl` is a Go [text/template](https://pkg.go.dev/text/template) over the top-level keys of `data.yaml`. With `nodeSubnet: 192.0.2.0/24` in `data.yaml`:

```yaml
apiVersion: v1alpha1
kind: KubeNodeConfig
nodeIP:
  validSubnets:
    - {{ .nodeSubnet }}
```

Templates see nothing else: no environment variables, no secrets and no node they are rendered for. A key that is missing in `data.yaml` fails the render with an error that names the file and the key.

## Talos contract

A Talos contract defines which config a Talos minor version generates and accepts. minos follows the minor version of `talosVersion`, not the version of its own Talos libraries. It supports 1.11 to 1.14 and refuses anything else.

**Moving to 1.14.** Under the 1.14 contract, Talos generates most Kubernetes settings and several machine settings as documents of their own instead of fields of the `v1alpha1` config. A `v1alpha1` patch that sets one of these fields then fails validation. So move such patches to the new documents in the same commit that raises `talosVersion` to 1.14:

| `v1alpha1` field | Document |
|---|---|
| `.cluster.apiServer` | `KubeAPIServerConfig` |
| `.cluster.controllerManager` | `KubeControllerManagerConfig` |
| `.cluster.scheduler` | `KubeSchedulerConfig` |
| `.cluster.network` | `KubeNetworkConfig`; the CNI is `KubeFlannelCNIConfig` |
| `.machine.kubelet` | `KubeletConfig`; its `nodeIP` is in `KubeNodeConfig` |
| `.machine.nodeLabels`, `.machine.nodeAnnotations`, `.machine.nodeTaints` | `KubeNodeConfig` |
| `.machine.network.nameservers`, `.machine.features.hostDNS` | `ResolverConfig` |

The table is not complete; the validation error names the field to move. The [Talos configuration reference](https://docs.siderolabs.com/talos/v1.14/reference/configuration/overview) describes all documents.

To use a CNI of your own under 1.14, delete the Flannel document that Talos generates:

```yaml
apiVersion: v1alpha1
kind: KubeFlannelCNIConfig
$patch: delete
```

Install settings stay in `.machine.install`. Talos 1.14 no longer generates that section, so minos adds it with the defaults of 1.13, `wipe: false` and `grubUseUKICmdline: true`.

Nodes that still run 1.13 refuse a 1.14 config. See [Upgrade](rollout.md#upgrade) for the order of the rollout.

## Secrets bundle

`talsecret.sops.yaml` is the output of `talosctl gen secrets`, encrypted with [SOPS](https://getsops.io). These steps use an [age](https://age-encryption.org) key; any other SOPS key source works too.

1. Create an age key if you have none:

   ```sh
   age-keygen -o keys.txt
   ```

   The command prints the public key. Move `keys.txt` out of the repository to the place where SOPS and minos look for it: `~/.config/sops/age/keys.txt` on Linux, `~/Library/Application Support/sops/age/keys.txt` on macOS, or any path in `SOPS_AGE_KEY_FILE`.

2. Put the public key into `.sops.yaml` in the root of the state repository:

   ```yaml
   creation_rules:
     - path_regex: \.sops\.yaml$
       age: <public key>
   ```

   Separate several public keys with commas.

3. Generate the bundle, encrypt it and delete the plaintext:

   ```sh
   talosctl gen secrets -o secrets.yaml
   sops -e --filename-override cluster/prod/talsecret.sops.yaml \
     --output cluster/prod/talsecret.sops.yaml secrets.yaml
   rm secrets.yaml
   ```

   For a cluster that already runs, take the bundle from the config of a control plane instead: `talosctl gen secrets --from-controlplane-config <file> -o secrets.yaml`.

4. Check that minos can read it:

   ```sh
   minos render prod
   ```

The bundle holds the cluster's CA keys. Whoever can decrypt it has full access to the cluster.

minos refuses a `talsecret.sops.yaml` that is not encrypted. The only way around the encrypted file is `render --secrets-plaintext <file>`, which uses one plaintext bundle for every cluster. It is meant for CI and tests with a throwaway bundle.

## Rendering

### render

```sh
minos render [cluster...] [--nodes <hostname>,...] [--out <dir>]
```

Writes the config of every node to `<out>/<cluster>/<hostname>.yaml`, by default below `<root>/rendered`. Without a cluster argument it renders all clusters.

Every config is validated strictly for the `metal` platform: a validation warning fails the render too. The only exceptions are the deprecation warnings for `.machine.files` and `.machine.baseRuntimeSpecOverrides`, because Talos 1.13 cannot read their replacements. Two renders of the same state and bundle are byte-identical.

Files are written with mode 0600 into a directory with mode 0700. minos asks before it writes outside `<root>/rendered` unless you pass `--yes`.

### diff

```sh
minos diff <old-dir> <new-dir>
```

Compares two render directories, for example from `minos render --out`, and lists the changes per node and path. It ignores formatting and the order of keys and documents, and shows only a fingerprint for keys that end in `key`, `token` or `secret`. Render both sides with the same bundle. A missing directory counts as empty, and differences do not fail the command.

### install-copies

```sh
minos install-copies [cluster...] --dir <dir> [--nodes <hostname>,...]
```

Renders every node and writes its config to `<dir>/<machine UUID>.yaml`, for a server that hands out configs by machine UUID during the installation. The files have mode 0600. A new directory gets mode 0700, an existing one keeps its mode. minos asks before it writes outside `<root>/rendered` unless you pass `--yes`, and writes nothing if two nodes share a machine UUID.
