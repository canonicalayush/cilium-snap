# Manifests (`cilium/manifests/`)

## Overview
Kubernetes objects applied by `cilium-snap.setup-k8s` for `mode=kubernetes`.

## Key Files & Directories
- `rbac.yaml`: `ClusterRole`/`ClusterRoleBinding` `cilium-snap`, bound to group `system:nodes` so each node's kubelet credentials can run the agent and `ciliumd`.
- `crds/`: Not in git. `build-scripts/components/cilium/build.sh` copies the ten Cilium CRD YAMLs here from the pinned upstream tag at build time.
