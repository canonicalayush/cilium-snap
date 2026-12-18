# Manifests (`cilium/manifests/`)

## Overview
Kubernetes objects applied by `cilium-snap.setup-k8s` for `mode=kubernetes`.

## Key Files & Directories
- `rbac.yaml`: Dedicated `ServiceAccount` `cilium-snap` (in `kube-system`), its token `Secret`, and `ClusterRole`/`ClusterRoleBinding` `cilium-snap` used by `cilium-agent` and `ciliumd` in Kubernetes mode.
- `crds/`: Not in git. `build-scripts/components/cilium/build.sh` copies the ten Cilium CRD YAMLs here from the pinned upstream tag at build time.
