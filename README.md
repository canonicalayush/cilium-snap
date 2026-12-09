# Cilium Standalone Snap

This repository packages [Cilium](https://github.com/cilium/cilium) as a
snap that runs `cilium-agent` on every node of a
[k8s-snap](https://github.com/canonical/k8s-snap) cluster bootstrapped with
`network.enabled=false` (or on a single host with no apiserver), with no
cilium-operator.

Two modes, switched with `snap set cilium-snap mode=...`:

- **standalone** (default): identities live in a separately-installed
  [etcd snap](https://snapcraft.io/etcd) used as the kvstore, and the
  `ciliumd` helper replaces the operator's duties (per-node pod CIDRs,
  pod labels, garbage collection).
- **kubernetes**: the agent uses CRD identities and CiliumNode IPAM against
  the cluster apiserver; `cilium-snap.setup-k8s` registers the CRDs and RBAC.

The snap also bundles the datapath compilation toolchain and host CNI
integration utilities Cilium needs at runtime.

## Documentation

- [Architecture](docs/architecture.md): how the snap is built and how
  it runs, with a diagram.
- [Setup](docs/setup.md): build, install, and first-run walkthrough.
- [Configuration](docs/configuration.md): every `snap set` key, and the
  multi-host/multi-agent recipe.
- [Testing](docs/testing.md): the smoke test suite and CI workflows.
- [Cilium Primer](docs/cilium-primer.md): a from-scratch reference on
  upstream Cilium itself, architecture, networking, CRDs, and debugging
  with cilium-dbg and Hubble, independent of this repo's packaging.
- [Findings](docs/findings.md): agent-summarised investigation
  write-ups.
- [Experiments](docs/experiments/pod-to-pod-network.md): a report on
  running two nodes with k8s-snap and tracing pod to pod traffic,
  including what failed. Done by hand, not with the helper scripts.

Every directory also has its own AGENTS.md with directory-local context
for coding agents, starting at the root [AGENTS.md](AGENTS.md).

## What this repository is responsible for

- **Snap packaging**: defining the cilium-snap specification in
  snap/snapcraft.yaml with classic confinement.
- **Upstream component builds**: fetching and compiling pinned versions
  of Cilium and the reference CNI plugins through build-scripts/.
- **Runtime service orchestration**: thin wrappers (`cilium/`) managing
  the agent and `ciliumd`, plus a one-shot command that configures and
  starts the external etcd snap as the kvstore.
- **ciliumd** (`ciliumd/`, Go): etcd-backed per-node CIDR carver, pod label
  sync from the kubelet, garbage collection, static policy validation and
  the kubernetes-mode CiliumNode loop. Exposed as `cilium-snap.ciliumctl`.
- **CNI deployment**: a host CNI installation command that installs
  `cilium-cni`, any missing reference plugins and the Cilium CNI config,
  without touching plugins k8s-snap already placed.

## Quick start

```bash
snapcraft --use-lxd
sudo snap install --dangerous --classic ./cilium-snap_*.snap
sudo snap install etcd
sudo cilium-snap.setup-etcd
sudo cilium-snap.install-cni
sudo snap services cilium-snap
```

Two-node k8s-snap walkthrough: [docs/setup.md](docs/setup.md).

See [docs/setup.md](docs/setup.md) for the full walkthrough and
[docs/configuration.md](docs/configuration.md) for every tunable,
including running multiple agents against one shared etcd instance.

## License

This project is licensed under the [GNU General Public License v3.0](LICENSE).
