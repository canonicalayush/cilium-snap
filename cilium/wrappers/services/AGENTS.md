# Service Wrappers (`cilium/wrappers/services/`)

## Overview
Daemon entrypoints started by systemd through snapd.

## Key Files
- `cilium-agent`: Mounts bpffs/cgroup2, stages the eBPF sources, restores `cilium-cni`, applies the etcd firewall, waits for etcd, resolves the node name, claims the node's pod CIDR (`ciliumd ipam claim`), quarantines invalid static policies, then assembles the `cilium-agent` flags for `MODE=standalone` (kvstore identities) or `MODE=kubernetes` (CRD identities, CiliumNode IPAM) and execs it. PATH and `LD_LIBRARY_PATH` come from the `environment:` block in `snapcraft.yaml`.
- `ciliumd`: Waits for etcd, exports the node name and execs `ciliumd run` (label sync + GC in standalone mode, CiliumNode podCIDR filler in kubernetes mode).
