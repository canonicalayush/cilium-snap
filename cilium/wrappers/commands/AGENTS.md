# Command Wrappers (`cilium/wrappers/commands/`)

## Overview
One-shot administrative entrypoints, exposed as `cilium-snap.<name>`.

## Key Files
- `install-cni`: Calls `cilium::cni::install`: installs `cilium-cni`, any missing reference plugins and the conflist, and records the files it created in `$SNAP_COMMON/installed-cni` (the remove hook deletes only those).
- `setup-etcd`: Writes the external etcd snap's config (ports 2479/2480), applies the iptables allow-list for non-loopback binds, restarts etcd and runs `ciliumd ipam init`.
- `setup-k8s`: Run once on a control plane; applies the shipped CRDs (server-side) and `manifests/rbac.yaml`.
- `ciliumctl`: Execs `ciliumd` (`ipam`, `gc`, `policy`, `node-name`).
