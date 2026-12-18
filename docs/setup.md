# Setup

For what each step does under the hood, see architecture.md. For every
tunable, see configuration.md.

## Prerequisites

- To build: [Snapcraft](https://snapcraft.io/snapcraft) and LXD.
  `snapcraft --use-lxd` runs the build inside an LXD container.
- To run: a host with a real Linux kernel, bpffs and cgroup2 must be
  mountable, on amd64 or arm64. Classic confinement, base core24.

## 1. Build the snap

```bash
snapcraft --use-lxd
```

Produces cilium-snap_<version>_<arch>.snap.

## 2. Install the snap

```bash
sudo snap install --dangerous --classic ./cilium-snap_*.snap
```

This runs the install hook, then the configure hook, then starts the
daemon. The daemon will not come up cleanly until etcd is reachable, see
step 3.

## 3. Install and configure etcd

Install the separately-maintained [etcd snap](https://snapcraft.io/etcd)
and configure it, once, on the host that will serve etcd:

```bash
sudo snap install etcd
sudo cilium-snap.setup-etcd
```

By default this binds etcd to loopback on 2479/2480 (k8s-snap's own etcd
owns 2379/2380) and initialises the cluster pod pool with
`cilium-snap.ciliumctl ipam init`.
A non-loopback bind is refused unless `etcd-allowed-cidrs` is set, and is
then guarded by an iptables allow-list. See the etcd section of
configuration.md, the config has no TLS or auth.

Re-run with --force after changing the bind address:

```bash
sudo cilium-snap.setup-etcd --force
```

## 4. Install the CNI plugin on the host

```bash
sudo cilium-snap.install-cni
```

Installs `cilium-cni`, any of loopback/portmap/host-local not already in
/opt/cni/bin, and the CNI config. Files it created are recorded in
$SNAP_COMMON/installed-cni; `snap remove` deletes exactly those.

## 5. Verify

```bash
sudo snap services cilium-snap
sudo cilium-snap.cilium-dbg status
```

On failure, check `cilium-dbg status --all-controllers` and
`journalctl -u snap.cilium-snap.cilium-agent.service`.

## 6. Run on a k8s-snap cluster

On a cluster bootstrapped with `network.enabled=false`, install the snap on
every node (control plane or worker). Node 1 serves etcd:

```bash
sudo snap install etcd
sudo snap set cilium-snap etcd-bind-address=<node1-ip>:2479 \
  etcd-listen-url=http://<node1-ip>:2479 etcd-allowed-cidrs=<node2-ip>/32
sudo cilium-snap.setup-etcd
```

The pod CIDR and service CIDR are read from k8s-snap's args files
(`/var/snap/k8s/common/args/kube-proxy`, `kube-apiserver`); override them with
`pod-cidr` / `service-cidr` before `setup-etcd`. Every other node only needs
`etcd-listen-url=http://<node1-ip>:2479`. On every node run
`sudo cilium-snap.install-cni`. Each agent then claims a free /24 from the pool
(`cilium-snap.ciliumctl ipam show --field node-cidr`), and `ciliumd` gives
every kubelet-managed pod its identity labels, so pods get connectivity with no
manual steps.

Cross-node pod traffic works out of the box under the default
`routing-mode=tunnel`. If you switch to `routing-mode=native`, provide routes
to peer pod CIDRs via `enable-auto-direct-node-routes=true` (shared L2 segment
only) or external / BGP routes.

To switch to Kubernetes mode, run once on a control plane
`sudo cilium-snap.setup-k8s` (which renders
`/var/snap/cilium-snap/common/k8s.kubeconfig` for the dedicated
`kube-system/cilium-snap` ServiceAccount), copy that file to every node, and
run `sudo snap set cilium-snap mode=kubernetes k8s-kubeconfig=/var/snap/cilium-snap/common/k8s.kubeconfig`
on every node.

## 7. Configure runtime options

```bash
sudo snap set cilium-snap debug=true
```

Full key reference in configuration.md, including the multi-agent setup.

## Uninstalling

```bash
sudo snap remove cilium-snap
```

Removes the CNI files install-cni recorded, removes the etcd firewall chain if
the `etcd` snap is disabled and inactive (retaining it with a warning
otherwise), and releases this node's IPAM claim and kvstore node records from
etcd. The etcd snap itself is not touched.
