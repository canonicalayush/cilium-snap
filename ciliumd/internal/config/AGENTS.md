# Config (`internal/config/`)

## Overview
Reads the ciliumd configuration from the environment exported by `cilium/lib.sh` (`cilium::common::setup_env`).

## Responsibilities
- Map env names (`MODE`, `ROUTING_MODE`, `POD_CIDR`, `SERVICE_CIDR`, `NODE_CIDR_MASK`, `IPV4_RANGE`, `NATIVE_ROUTING_CIDR`, `CLUSTER_NAME`, `K8S_KUBECONFIG`, `ETCD_ENDPOINT`, `GC_INTERVAL`, `POLICIES_DIR`, `POLICIES_REJECTED_DIR`, `K8S_SNAP_ARGS_DIR`) to `Config`, applying defaults and rejecting invalid `MODE`, `NODE_CIDR_MASK` and `GC_INTERVAL`.
- Resolve the node name through `k8ssnap.NodeName`.

## Key Files & Directories
- `config.go`, `config_test.go`.
