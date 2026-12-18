# End-to-End Tests (`tests/e2e/`)

## Overview
Scenarios that need more than one machine and a real Kubernetes cluster, unlike the single-host smoke suite.

## Key Files
- `two-node.sh`: Drives two k8s-snap machines bootstrapped with `network.enabled=false`. Inputs: `NODE1_EXEC`, `NODE2_EXEC` (command prefixes that run as root on each node, e.g. `lxc exec <vm> --`), `SNAP_FILE`, optional `E2E_POD_CIDR`, `ETCD_ALLOWED_CIDRS`, `E2E_SERVER_IMAGE`, `E2E_CLIENT_IMAGE`. Stages: install, per-node CIDR carving, label-synced pods, cross-node traffic, CCNP enforcement, GC, kubernetes mode. Exits non-zero at the first failure and names the stage.

## Conventions
- Each stage calls `stage "<name>"`; failures go through `die` or `set -e` so the stage is always reported.
- Needs `jq` on the machine running the script.
