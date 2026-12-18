# Kubernetes mode (`internal/k8smode/`)

## Overview
Support for `mode=kubernetes`, where cilium-agent runs with CRDs and `--ipam=cluster-pool` but there is no cilium-operator.

## Responsibilities
- `Run`: every 5s set `spec.ipam.podCIDRs` of the node's CiliumNode from its etcd IPAM claim when it is empty.
- `Cluster.GCKinds`: claim GC with CiliumNode existence as liveness, and CiliumNode GC (no Node, delete guarded by UID precondition).

## Key Files & Directories
- `k8smode.go`, `k8smode_test.go`.
