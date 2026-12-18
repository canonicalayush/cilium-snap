# Configuration

Every runtime option is a snap key, set with
`snap set cilium-snap <key>=<value>`. The configure hook validates the
values (a bad one is rejected with `invalid <key>: <value>`), renders the
active value of every key into $SNAP_DATA/config.env, falling back to
cilium/defaults.env for anything unset, and restarts cilium-agent and
ciliumd when the rendered file changed.

## Core keys

| Key | Default | Meaning |
|---|---|---|
| `mode` | standalone | `standalone` (kvstore identities, ciliumd label sync) or `kubernetes` (CRD identities, CiliumNode IPAM; run `cilium-snap.setup-k8s` first). |
| `debug` | false | Verbose agent logging. |
| `ipam` | cluster-pool | IPAM mode (standalone). cluster-pool needs a per-node range, carved by ciliumd. delegated-plugin also works but needs an external CNI IPAM plugin. Other upstream modes need an apiserver. |
| `routing-mode` | tunnel | `tunnel` (overlay default, matches k8s-snap and upstream Cilium) or `native`. `local-router-ipv4` is only passed in native mode. |
| `native-routing-cidr` | (empty) | Required by native routing plus masquerade. Empty uses the cluster pod CIDR (`cilium-snap.ciliumctl ipam show --field pod-cidr`). |
| `local-router-ipv4` | 169.254.1.1 | Required by delegated-plugin IPAM, harmless under cluster-pool. |
| `enable-ipv4` / `enable-ipv6` | true / false | Single-stack IPv4 by default. |
| `egress-interface` | (empty) | Interface used for masquerade. Empty auto-detects the default-route interface at every start. |
| `bpf-root` | /sys/fs/bpf | Where bpffs is mounted. |
| `cgroup-root` | /run/cilium/cgroupv2 | Where cgroup2 is mounted. |
| `extra-args` | (empty) | Extra flags appended to the cilium-agent invocation. Shell-escaped by the configure hook. |

## IPAM and node keys

| Key | Default | Meaning |
|---|---|---|
| `pod-cidr` | (empty) | Cluster pod CIDR. Read only on initial pool creation by `cilium-snap.ciliumctl ipam init` (run by `setup-etcd`); changing it later requires `cilium-snap.ciliumctl ipam init --force`. Empty takes `--cluster-cidr` from k8s-snap's `args/kube-proxy`, else 10.20.0.0/16. |
| `service-cidr` | (empty) | Cluster service CIDR, excluded from carving. Read only by `ipam init` (requires `--force` to change after init). Empty takes `--service-cluster-ip-range` from `args/kube-apiserver` (control plane only), else none. |
| `node-cidr-mask` | 24 | Prefix length (16-30) of the per-node block carved from the pod CIDR. Read only by `ipam init` (requires `--force` to change after init). |
| `ipv4-range` | (empty) | Empty carves this node's block from the pool in etcd. A CIDR is an explicit override, still collision-checked against other nodes, the service CIDR and local interfaces. |
| `node-name` | k8s-snap kubelet hostname, else lowercase hostname | This node's name in the kvstore and as claim owner. Must be distinct per node and match the Kubernetes node name. |
| `cluster-name` / `cluster-id` | default / 0 | Namespaces this agent's kvstore state when several agent groups share one etcd. cluster-id must be 0-255; cilium rejects anything above. |
| `enable-auto-direct-node-routes` | false | Installs direct routes between node pod CIDRs, no overlay. Only works when the agent hosts share one L2 segment. |
| `gc-interval` | 15m | How often ciliumd garbage-collects stale identity masters and IPAM claims. A Go duration. |
| `k8s-kubeconfig` | mode-dependent | Credentials ciliumd (label sync, kubernetes mode) and, in kubernetes mode, the agent use. Defaults to `/etc/kubernetes/kubelet.conf` in standalone mode and `/var/snap/cilium-snap/common/k8s.kubeconfig` (rendered by `setup-k8s`) in kubernetes mode. |

## etcd keys

Cilium's etcd listens on 2479 (client) and 2480 (peer) so it never collides
with k8s-snap's etcd on 2379/2380.

| Key | Default | Meaning |
|---|---|---|
| `etcd-listen-url` | http://127.0.0.1:2479 | Where the agent and ciliumd look for etcd. |
| `etcd-wait-seconds` | 60 | How long a wrapper waits for etcd to be healthy; the service exits non-zero (and is restarted) if it is not. |
| `etcd-bind-address` | 127.0.0.1:2479 | The client URL setup-etcd renders into the etcd snap's config (wildcard `0.0.0.0`/`*` and IPv6 addresses are rejected). Re-run `cilium-snap.setup-etcd --force` after changing this. |
| `etcd-allowed-cidrs` | (empty) | Space/comma separated CIDRs allowed to reach a non-loopback etcd. Required whenever `etcd-bind-address` is not loopback (setup-etcd exits 1 with `refusing to bind etcd to <addr> without etcd-allowed-cidrs`). |

## Pod labels (standalone mode)

Without an apiserver the agent gives every CNI-created endpoint the label
`reserved:init`, which default-denies traffic. `ciliumd run` lists the pods
the local kubelet manages (kubelet.conf, field selector `spec.nodeName`),
derives the labels Cilium would assign (app labels, service account,
`io.kubernetes.pod.namespace`, `io.cilium.k8s.policy.cluster`, and the
`kubernetes.io/metadata.name` namespace label; kubelet credentials cannot
read other namespace labels or named ports) and patches them onto the
matching endpoints. Endpoints that match no pod are left alone. Without a
kubelet.conf the service idles.

## Policy

Standalone mode loads static policy from `$SNAP_COMMON/policies`
(`--static-cnp-path`). Use `cilium-snap.ciliumctl policy`:

```bash
sudo cilium-snap.ciliumctl policy validate policy.yaml
sudo cilium-snap.ciliumctl policy install policy.yaml   # validates, then atomic rename
sudo cilium-snap.ciliumctl policy list
sudo cilium-snap.ciliumctl policy remove policy      # by name
```

A file dropped into the directory by hand that fails validation is moved to
`$SNAP_COMMON/policies-rejected/` before the agent starts (an invalid file
would crash-loop it). Policy is not distributed: install it on every node.
In kubernetes mode, policy comes from CiliumNetworkPolicy objects via
`kubectl`.

## Garbage collection

Every `gc-interval`, one `ciliumd` (the winner of an etcd try-lock) removes:

- in standalone mode: kvstore identity masters
  (`cilium/state/identities/v1/id/<n>`) with no slave key, and IPAM claims
  whose node has no kvstore node record;
- in kubernetes mode: IPAM claims whose node has no CiliumNode, and
  orphaned CiliumNodes with no Node object.

An entry is deleted only when it is a candidate in two consecutive rounds
with an unchanged version. `cilium-snap.ciliumctl gc --once` runs a single round under
the same lock; two invocations delete. CiliumIdentity CRD objects are not
collected (kubernetes mode leaks them when pods churn; there is no operator).

## Running on several nodes

Isolation between agent groups sharing one etcd comes from cluster-name,
cluster-id and distinct node-name values. Per-node pod blocks come from the
carver; nothing needs to be set by hand.

On the host that serves etcd:

```bash
sudo snap set cilium-snap etcd-bind-address=<etcd-host-ip>:2479 \
  etcd-listen-url=http://<etcd-host-ip>:2479 etcd-allowed-cidrs=<other-node-cidr>
sudo cilium-snap.setup-etcd --force
```

setup-etcd then maintains the `CILIUM-SNAP-ETCD` iptables chain (loopback and
the allowed CIDRs accepted, everything else dropped on ports 2479/2480); the
agent wrapper reapplies it at every start. The remove hook deletes the chain
only when the `etcd` snap is disabled and inactive (or not installed), and
otherwise retains it with a warning.

On every other host:

```bash
sudo snap set cilium-snap etcd-listen-url=http://<etcd-host-ip>:2479
```

Ensure `cilium-snap.ciliumctl ipam show --field node-cidr` reports a distinct
block on every node. A claim for a node that disappears is garbage-collected
after its kvstore node record expires (15 minutes) plus two GC rounds;
`cilium-snap.ciliumctl ipam release --node <name>` frees it immediately.

All nodes sharing one etcd instance must use the same cluster-name.

With the default `routing-mode=tunnel`, cross-node pod traffic is encapsulated
automatically. If you switch to `routing-mode=native`, provide routes to peer
pod CIDRs via `enable-auto-direct-node-routes=true` (shared L2 segment only)
or external / BGP routes.

## Security posture

- etcd is plaintext HTTP without authentication; the `CILIUM-SNAP-ETCD`
  allow-list (IPv4 allow-list plus IPv6 `DROP` on the etcd ports) is its only
  protection.
- For non-loopback binds, `setup-etcd` installs and enables a self-contained
  `/etc/systemd/system/cilium-snap-etcd-firewall.service` ordered
  `Before=snap.etcd.etcd.service` so the chain is restored on boot before etcd
  listens (with no `$SNAP` dependency, so it is also retained alongside the
  live rules if `snap remove` runs while `etcd` is still enabled or active).
- In kubernetes mode `cilium-snap.setup-k8s` provisions a dedicated
  `ServiceAccount` (`kube-system/cilium-snap`) with cluster-wide read access to
  pods, namespaces, services, and nodes, and cluster-wide write access to
  CiliumNodes, CiliumIdentities, and CiliumEndpoints through
  `cilium/manifests/rbac.yaml`, written to `$SNAP_COMMON/k8s.kubeconfig`
  (`0600`, root-owned). Every node shares this same long-lived token, so
  compromising any single node exposes cluster-wide Cilium CRD write access
  until the token is rotated across all nodes.
- There is no automatic credential rotation or revocation. To rotate or revoke
  the Kubernetes-mode token, delete the `kube-system/cilium-snap-token` Secret
  (`k8s kubectl -n kube-system delete secret cilium-snap-token`), re-run
  `sudo cilium-snap.setup-k8s`, copy the new
  `/var/snap/cilium-snap/common/k8s.kubeconfig` to every node, and restart
  `cilium-snap`.
