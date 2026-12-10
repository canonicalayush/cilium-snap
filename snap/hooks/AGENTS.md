# Snap Hooks Directory (`snap/hooks/`)

## Overview
Contains the snap lifecycle hook scripts invoked by `snapd` during installation and configuration events.

## Responsibilities
- `install`: Runs once upon snap installation. Initializes state and runtime directories (e.g., `/var/snap/cilium-snap/...`).
- `configure`: Executed upon installation and whenever `snap set cilium-snap ...` is invoked. Validates and reads snap configuration settings (rejecting bad values with `invalid <key>: <value>`), generates runtime environment files (such as `$SNAP_DATA/config.env`), and restarts `cilium-agent` and `ciliumd` so the new values take effect.
- `remove`: Runs once upon snap removal. Releases the node's IPAM claim and kvstore node records (best effort), deletes the CNI files `install-cni` recorded in `$SNAP_COMMON/installed-cni`, and removes the etcd firewall chain. Sources `$SNAP/cilium/lib.sh`.
