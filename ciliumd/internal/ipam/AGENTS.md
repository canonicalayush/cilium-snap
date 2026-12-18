# IPAM (`internal/ipam/`)

## Overview
Carves per-node pod CIDRs out of the cluster pod CIDR and records them in etcd (`cilium-snap/ipam/config`, `cilium-snap/ipam/claims/<node>`), replacing the cilium-operator cluster-pool allocator.

## Responsibilities
- `Init`: store the pool (flags/snap keys, then k8s snap args, then fallback `10.20.0.0/16`).
- `Claim`: idempotent claim under the `cilium-snap/ipam/lock` mutex; explicit ranges are collision-checked against other nodes, the service CIDR and local interfaces.
- `Release`, `Show`, `Carve`, `LocalPrefixes`.

## Key Files & Directories
- `ipam.go`, `ipam_test.go`.
