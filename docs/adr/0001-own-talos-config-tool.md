# Replace talhelper with our own Go tool, not topf

talhelper was archived after v3.1.17. We replace it with our own Go tool, built on
Talos machinery, rather than adopting `postfinance/topf`, `talstomize` or plain
`talosctl`. The tool both renders the machine configs and runs the rollout. topf
came closest (five of our six must-haves natively), but it has no drain around a
rebooting apply and no wait for all pods in the cluster, it is pre-1.0 with a
two-person core, and its format is still moving. We chose to own an exact fit and
accept the cost: every Talos config-contract change (1.14 documents, 1.15) lands
on us.

## Consequences

- **Declared state:** a topf-inspired directory layout of plain Talos patches,
  layered all → role → node, under a schema of our own (not topf-compatible).
  talhelper's per-node fields (`hostname`, `ipAddress`, `networkInterfaces`,
  `nodeLabels`, `installDiskSelector`, `volumes`) become patches.
- **Templating:** `*.yaml.tpl` patches are Go templates over an explicit data file.
  A missing key is an error. There is no envsubst and no templating against the
  config built so far, so a render depends only on files in git.
- **Secrets:** `talsecret.sops.yaml` stays a plain Talos `secrets.Bundle`. The tool
  decrypts it in-process with the sops library, so it is a single binary with no
  silent plaintext fallback.
- **Code:** written greenfield. The talhelper transforms we rely on are borrowed
  with attribution (BSD-3-Clause).
- **No declared exit:** if the tool becomes a burden, the decision is revisited
  then.
