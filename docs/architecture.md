# Architecture

cilium-snap packages Cilium's agent to run on every node of a k8s-snap
cluster (without `cilium-operator`) or on a single host with no apiserver,
supporting both `standalone` (kvstore/etcd) and `kubernetes` (CRD/apiserver)
modes.

![cilium-snap architecture](cilium-snap-architecture.svg)

The editable source for this diagram is
[cilium-snap-architecture.excalidraw](cilium-snap-architecture.excalidraw),
open it at [excalidraw.com](https://excalidraw.com).
Note: the diagram predates the `ciliumd` refactor (it still depicts
`cilium-agent-wrapper` and `cilium-ipam-reserve`).

## Why no apiserver

Under Kubernetes, Cilium gets identity allocation, policy distribution and
load-balancer state from apiserver-registered CRDs. In `standalone` mode
(no apiserver), the agent needs a kvstore instead. This is not optional:
leaving --kvstore unset silently switches identity-allocation-mode to crd,
which then blocks forever waiting for an apiserver that does not exist.

This snap closes that gap with the separately-installed
[etcd snap](https://snapcraft.io/etcd) as a hard runtime dependency,
configured through the setup-etcd command.

Which CRDs are and aren't replaced is covered in detail, with upstream
source evidence, in findings/crd-replacement.md and
findings/etcd-role.md (agent-summarised research docs, see
findings.md). Short version: etcd carries three state families for this
snap, identities, node records, and pod IP-to-identity mappings, and
the agent both writes and reads all three back. In `standalone` mode,
network policy distribution and load-balancer state have no delivery
mechanism (other than static policy files, see configuration.md); in
`kubernetes` mode, policies and Services/EndpointSlices come from the
apiserver.

## Build time

snapcraft.yaml builds these parts, in order:

- **build-deps**: Go toolchain and C build tooling shared by the component
  builds.
- **cilium**: builds cilium-agent, cilium-dbg, hubble, the CNI plugin, and
  the eBPF datapath C sources from build-scripts/components/cilium
  (pinned v1.20.0), and copies the ten Cilium CRD manifests the agent uses
  to `cilium/manifests/crds/`.
- **cni-plugins**: builds the reference CNI plugins (loopback, portmap,
  host-local), pinned v1.9.1.
- **llvm**: stages clang-18 and llvm-18. This is a runtime dependency, not
  just a build one: the agent shells out to clang to compile datapath
  templates while running.
- **runtime-deps**: stages iproute2, iptables, ipset, kmod, libatomic1,
  bpftool, rsync, and etcd-client (etcdctl, used by the wrappers to wait
  for etcd, not the etcd server).
- **cilium-scripts**: installs the repository's `cilium/` directory
  (wrappers, `lib.sh`, `defaults.env`, `manifests/rbac.yaml`) as `$SNAP/cilium`.
- **ciliumd**: builds the Go helper in `ciliumd/` to `$SNAP/bin/ciliumd`.

Each upstream component in build-scripts/components/ has a repository URL,
a pinned version (tag or full commit SHA), and a build.sh.
build-component.sh clones the pin and runs the build script.

Confinement is classic: the agent mounts bpffs and cgroup2, attaches tc
and XDP programs, drives netlink and iptables, and writes CNI files to the
host. None of that works under strict confinement.

## Apps

- **cilium-agent**: daemon, runs `cilium/wrappers/services/cilium-agent`.
- **ciliumd**: daemon, runs `ciliumd run` (label sync in standalone mode, the
  CiliumNode podCIDR loop in kubernetes mode, and GC in both).
- **ciliumctl**: the ciliumd CLI (`ipam`, `gc`, `policy`, `node-name`).
- **cilium-dbg**, **hubble**: debug and observability CLIs.
- **install-cni**, **setup-etcd**, **setup-k8s**: one-shot commands.

## Code layout

Wrappers stay thin (source `cilium/lib.sh`, call `cilium::common::setup_env`,
wait, exec). Shared shell lives in `cilium/lib.sh` as
`cilium::<category>::<name>` functions. Everything with logic is Go in
`ciliumd/`: `internal/ipam` (carver), `labelsync`, `gc`, `policy`, `k8smode`,
over a small `store` interface (etcd, plus an in-memory fake for tests).

## Lifecycle hooks

- **install** (once): creates the state, lib and policy directories.
- **configure** (on install and every `snap set`): validates the config
  keys, reads each through snapctl, falling back to defaults.env, and
  renders $SNAP_DATA/config.env. Restarts cilium-agent and ciliumd only if
  the rendered file changed and the services are already running.
- **remove** (once): releases this node's IPAM claim and node records from
  etcd (best effort), deletes exactly the CNI files install-cni recorded, and
  removes the etcd firewall chain only when the `etcd` snap is disabled and
  inactive (or not installed), retaining it with a warning otherwise.

## Agent startup sequence

The cilium-agent wrapper is the daemon's actual entrypoint. On every start it:

1. Sources defaults.env, then config.env.
2. Creates the state, lib, policy and run directories.
3. Mounts bpffs and cgroup2 if not already mounted.
4. Refreshes the eBPF datapath sources into a writable directory (the
   agent compiles them at runtime, so lib-dir must be writable).
5. Restores cilium-cni in /opt/cni/bin (k8s-snap removal wipes it) and
   applies the etcd firewall when etcd is bound beyond loopback.
6. Waits for etcd to report healthy; exits non-zero if it does not.
7. Resolves the node name and claims this node's pod CIDR
   (`ciliumd ipam claim`).
8. Quarantines invalid static policy files.
9. Builds the flag set for the configured mode and execs cilium-agent.

In standalone mode `--kvstore=etcd` and `--identity-allocation-mode=kvstore`
are hard-coded, never exposed as a config key, because of the apiserver-fallback
failure mode above. In kubernetes mode the agent gets `--enable-k8s=true`,
CRD identities and `--ipam=cluster-pool --ipv4-range=auto`.

## Operator duties, replaced

With no cilium-operator, `ciliumd` covers what matters:

| Operator duty | Replacement |
|---|---|
| Per-node CIDR allocation (cluster-pool) | `ciliumd ipam`: carves a free block from the pool in etcd under an etcd lock, rejecting overlaps with other claims, the service CIDR and local interfaces. Claims live at `cilium-snap/ipam/claims/<node>`. |
| CiliumNode `spec.ipam.podCIDRs` (kubernetes mode) | `ciliumd run` patches it from the claim every 5 s. |
| CRD registration | `setup-k8s` applies the CRD YAML the operator would have registered, plus RBAC. |
| kvstore identity GC | `ciliumd` GC, two-round rule. |
| CiliumNode GC | `ciliumd` GC (kubernetes mode). |
| Pod labels (standalone, no apiserver) | `ciliumd` label sync from the kubelet pod list. |
| CNP validation | `ciliumctl policy validate`. |

## IPAM claims

Claims are not lease-bound: a node that disappears without a clean removal
leaves its claim until GC removes it (its kvstore node record, which is leased
for 15 minutes, is gone and the claim was a candidate in two consecutive GC
rounds). Overlap and exhaustion errors are explicit: `overlaps node <n>`,
`overlaps service CIDR`, `overlaps local interface <prefix>`,
`ipam pool <base> exhausted`.

## etcd and CNI setup

setup-etcd is a one-shot command, run once on the host that will serve
etcd. It renders the etcd snap's config file (ports 2479/2480), enables
periodic compaction (the agent writes heartbeat keys continuously), refuses
a non-loopback bind without `etcd-allowed-cidrs` (the config carries no TLS
or auth) and otherwise installs the iptables allow-list, then initialises
the IPAM pool.

install-cni is a one-shot command that installs the Cilium CNI plugin, any
reference plugin not already present, and the CNI conflist, recording what it
created. There is no kubelet here to do this, so the snap does it directly.

## Runtime directory layout

- $SNAP_DATA/config.env: rendered configuration.
- $SNAP_COMMON/cilium/state, $SNAP_COMMON/cilium/lib: agent state and lib
  dirs.
- $SNAP_COMMON/policies, $SNAP_COMMON/policies-rejected: static policy and
  quarantined files.
- $SNAP_COMMON/installed-cni: files install-cni created, for removal.
- /sys/fs/bpf, /run/cilium/cgroupv2: bpffs and cgroup2 mounts
  (configurable).
- /opt/cni/bin, /etc/cni/net.d: host CNI install target.
- /var/snap/etcd/common/etcd.conf.yml: etcd config, in the separate
  etcd snap's own data area.

See setup.md for installing, configuration.md for every tunable, and
testing.md for how this is verified.
