# Garbage collection (`internal/gc/`)

## Overview
Replaces the cilium-operator duties that matter without it: kvstore identity master GC and IPAM claim GC (CiliumNode GC lives in `internal/k8smode`).

## Responsibilities
- `Sweep`: two-round rule, a candidate is deleted only if the previous round saw it unchanged (marks under `cilium-snap/gc/marks/<kind>/`).
- `Once`/`Run`: one round or a ticker under the cluster-wide `cilium-snap/gc/lock` (`TryLock`).
- `IdentityCandidates` (masters without a slave key) and `ClaimCandidates` (claims of nodes with no node record, or no CiliumNode via `k8sLive`; never the own node).

## Key Files & Directories
- `gc.go`: `Kind`, `Sweep`, `Once`, `Run`.
- `identity.go`: identity and claim kinds.
- `gc_test.go`.
