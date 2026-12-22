# Rollout

`apply` and `upgrade` change a cluster strictly one node at a time, control planes first, then workers, in the order of `minos.yaml`. Between two nodes they wait at a [gate](#gate) until the cluster is healthy again. `upgrade-k8s` changes the cluster as a whole and runs the gate on every node afterwards. Any error or timeout stops the rollout, and the next node is not touched.

- [Requirements](#requirements)
- [Plan](#plan)
- [Apply](#apply)
- [Upgrade](#upgrade)
- [Upgrade Kubernetes](#upgrade-kubernetes)
- [Gate](#gate)
- [Resume](#resume)
- [Drain](#drain)
- [Timeouts](#timeouts)
- [Ctrl-C](#ctrl-c)
- [talosconfig](#talosconfig)

## Requirements

- The machine that runs minos reaches the Talos API of the control planes and the Kubernetes API at the cluster endpoint. It reaches the workers through the control planes.
- minos can decrypt the cluster's [secrets bundle](state.md#secrets-bundle). It needs no talosconfig or kubeconfig.
- For `plan` and `upgrade`, the nodes run an Image Factory image. minos compares schematic IDs and reports an error for a node that has none.
- For `upgrade`, the nodes run Talos 1.13 or newer. minos uses the upgrade API that was added in 1.13 and has no fallback, so upgrade older nodes with `talosctl upgrade`.

`plan`, `apply` and `upgrade` take `--nodes <hostname>,...` to limit them to some nodes. The gate still checks etcd on all control planes and the pods of the whole cluster.

## Plan

```sh
minos plan <cluster>
```

Read-only. For each node, `plan` shows

- the diff between the running and the rendered config, from a dry run on the node,
- how the config would be applied: without a reboot, with a reboot, or staged until the next reboot,
- whether the node needs an upgrade, because its Talos version or schematic ID differs from the state, and
- whether the config would change the Kubernetes version, which only `upgrade-k8s` does.

The diff can show secrets in clear text if they change. A node that cannot be planned is reported with its error; the other nodes are still planned, and the command fails at the end.

## Apply

```sh
minos apply <cluster>
```

Before it touches a node, `apply` compares the Kubernetes versions in the rendered configs with those in the active configs: the image tags of the kubelet and, on control planes, of kube-apiserver, kube-controller-manager and kube-scheduler. If one would change, it refuses the rollout and points to `minos upgrade-k8s`. Node by node, a kubelet could end up newer than the API servers.

It then records which pods are not Ready, the baseline for the gate, and does this for each node:

1. Dry run. A node whose config would not change is up to date and is only [verified](#resume).
2. Ask for confirmation, unless `--yes` is set. Declining stops the rollout.
3. [Drain](#drain) the node if the change reboots it. `--force-drain` drains every node that changes.
4. Apply the config in the mode the dry run resolved. A staged config takes effect at the next reboot, and minos reports the node as staged, not as done.
5. Pass the [gate](#gate).

## Upgrade

```sh
minos upgrade <cluster>
```

Upgrades Talos to the installer image made from `talosVersion` and `schematic.yaml`, which `render` also puts into the configs. A patch that overrides `.machine.install.image` has no effect on `upgrade`. A changed schematic needs an upgrade too. For each node:

1. Read the running Talos version and schematic ID. A node that already matches is up to date and is only [verified](#resume).
2. Ask for confirmation, unless `--yes` is set. Declining stops the rollout.
3. [Drain](#drain) the node, always. minos does not use the drain built into Talos.
4. Pull and install the image, then reboot the node.
5. Pass the [gate](#gate).

**An upgrade does not apply configs.** If the config changes too, run `apply` first, then `upgrade`.

The order is the other way round when the running Talos does not know the new config. From 1.13 to 1.14 this is always so, because the [1.14 contract](state.md#talos-contract) uses documents that 1.13 refuses. `plan` then shows an error for every node, and `apply` stops at the first dry run without changing anything. Run `upgrade` first and `apply` after it: Talos 1.14 still reads the config the node already has.

## Upgrade Kubernetes

```sh
minos upgrade-k8s <cluster> --dry-run
minos upgrade-k8s <cluster>
```

Upgrades Kubernetes on the whole cluster to `kubernetesVersion` in `data.yaml`, starting from the lowest version among the running control-plane and kube-proxy pods. There is no flag for the target: change the state first. Kubernetes can only be upgraded by one minor version at a time.

minos uses the library behind `talosctl upgrade-k8s` with its default settings:

1. Ask once for confirmation, unless `--yes` is set.
2. Record the pod baseline for the gate.
3. Check that Talos supports the new version and that the cluster uses no removed APIs, flags or feature gates, then pull the images on the nodes.
4. Update kube-apiserver, then kube-controller-manager, then kube-scheduler, each on one control plane after the other, then the kube-proxy image.
5. Update the kubelet node by node.
6. Sync the manifests that Talos manages. On Talos 1.13 and newer this uses server-side apply and prunes manifests that are gone.
7. Pass the [gate](#gate) on every node, control planes first.

minos does not drain nodes for a Kubernetes upgrade.

`--dry-run` shows the component and manifest changes and changes nothing. It does not ask, pulls no images and sends every config apply as a dry run.

### Extra manifests

The manifest sync includes the URLs in `.cluster.extraManifests` and, under the 1.14 contract, in `KubeExternalManifestConfig` documents. Pin these URLs to a release. With a URL that points to a branch or to `latest`, a Kubernetes upgrade also installs whatever is there on that day.

To roll out a new manifest version only, change the URL, run `apply`, then run `upgrade-k8s`. If the cluster already runs `kubernetesVersion`, `upgrade-k8s` only syncs the manifests and runs the gate.

## Gate

After each change, also after one without a reboot, minos waits for these checks in order:

1. The boot ID has changed (only after a reboot).
2. The Kubernetes node is Ready. If this run cordoned the node, minos uncordons it now.
3. On control planes, the kubelet runs the static pods that Talos renders, and they are Ready.
4. On control planes, etcd is healthy and the node's kube-apiserver is Ready. Healthy means that every declared control plane is a voting member without errors, there are no other members, and all agree on the leader.
5. Every pod in the cluster is Ready. Pods that were not Ready or were terminating before the rollout started do not count, nor do Job pods and completed pods.

Check 3 closes a gap after changes without a reboot. Talos renders new static pods at once, but the kubelet picks them up only at its next poll, about 20 seconds later, and until then the old pods still look Ready. So minos compares the `talos.dev/` annotations of the pods Talos renders with those of the running pods, and they must match on two polls in a row. This keeps the control planes from restarting their static pods at the same time.

## Resume

To continue a stopped rollout, fix the cause and run the same command again. Nodes that are up to date are not changed again, but each must be healthy before the rollout moves past it: it must not be cordoned and must pass the gate without the boot ID check. So a node that was changed but did not come back stops the rollout again.

minos never uncordons a node that it did not cordon in the same run. If the stopped run left a node cordoned, check it and run `kubectl uncordon <node>` before you resume. Otherwise the node [stays cordoned](#drain), or stops the rollout if it is already up to date.

For `upgrade-k8s`, run the same command again too. It detects the starting version again. If only kubelets are left on the old version, it updates those.

## Drain

minos cordons the node, evicts its pods through the eviction API and waits until they are gone. DaemonSet pods, static pods and finished pods stay. minos never deletes a pod instead of evicting it. The [gate](#gate) uncordons the node.

A node that was already cordoned before the run is drained and changed too, but stays cordoned, and the report says so. Pods that can run only on that node, for example because of local storage, cannot come back while it is cordoned. If they were Ready before the rollout started, the gate waits for them until its timeout and stops the rollout.

| Answer to an eviction | What minos does |
|---|---|
| Refused by a PodDisruptionBudget (HTTP 429) | Retries after 5s and doubles the wait up to 2m. After 10m of waiting it stops the rollout and names the budget |
| Pod covered by more than one PodDisruptionBudget | Stops the rollout at once, because the eviction API always refuses such a pod |
| No answer: connection refused, reset or timed out, API unavailable, or an admission webhook that cannot be reached | Retries with the same waits and logs each retry |
| Any other error, such as 403 or a denial by a webhook | Stops the rollout at once |

The retries for missing answers also cover cordoning, uncordoning and the reads around them. When a drain fails, the node stays cordoned and its config or Talos version is unchanged. Resuming drains it again.

## Timeouts

| Wait | Timeout |
|---|---|
| Evicted pods are gone | 10m |
| Boot ID has changed | 15m |
| Node is Ready | 10m |
| Static pods are current and Ready | 10m |
| etcd is healthy and kube-apiserver is Ready | 10m |
| Pods are Ready | 15m |
| One read or change call | 2m |
| Install and reboot calls of `upgrade` | 15m |
| Kubernetes upgrade of `upgrade-k8s` | 1h |

Within a wait, minos checks every 5s, and a failed or unanswered check counts as "not yet". A timeout stops the rollout, leaves the node as it is and names what minos was waiting for. The timeouts are fixed.

## Ctrl-C

The first Ctrl-C lets a running change finish, stops before the next step and prints the state each node is left in. During `upgrade-k8s`, the running change is the whole Kubernetes upgrade, so minos stops only before the gate. A second Ctrl-C exits at once.

## talosconfig

```sh
minos talosconfig <cluster> [--out <file>]
```

Writes a talosconfig for `talosctl`, by default to `<root>/rendered/<cluster>/talosconfig` with mode 0600. The control planes are the endpoints, and all nodes are the default nodes, so pass `-n` to `talosctl` for a command that is meant for one node. The `os:admin` client cert expires after 8 hours; run the command again for a new one. minos asks before it writes outside `<root>/rendered` unless you pass `--yes`.
