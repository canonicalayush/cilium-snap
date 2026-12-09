# k8s snap facts (`internal/k8ssnap/`)

## Overview
Reads what the k8s snap writes on every node: service argument files under `/var/snap/k8s/common/args`.

## Responsibilities
- Parse `--key="value"` argument files.
- Discover the pod CIDR (`kube-proxy --cluster-cidr`), service CIDR (`kube-apiserver --service-cluster-ip-range`, control plane only) and the node name (`NODE_NAME`, kubelet `--hostname-override`, lower-cased hostname).

## Key Files & Directories
- `k8ssnap.go`, `k8ssnap_test.go`.
