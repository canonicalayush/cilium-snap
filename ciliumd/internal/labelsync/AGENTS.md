# Label sync (`internal/labelsync/`)

## Overview
Gives endpoints of local pods their identity labels in standalone mode. cilium-agent runs with `--enable-k8s=false`, so every pod endpoint starts as `reserved:init`, which is default-deny.

## Responsibilities
- `Reconcile`: match endpoints to pods by IPv4, patch labels when they differ, and patch again to clear `reserved:init`.
- `Run`: pod informer (`spec.nodeName` field selector, kubelet credentials) with a 30s resync; waits for a missing kubeconfig instead of failing.

## Key Files & Directories
- `labelsync.go`, `labelsync_test.go`.
