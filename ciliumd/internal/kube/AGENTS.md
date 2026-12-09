# Kubeconfig (`internal/kube/`)

## Overview
Loads the kubeconfig (default `/etc/kubernetes/kubelet.conf`) used by label sync and Kubernetes mode.

## Responsibilities
- `Load` once; `Wait` retries every 30s while the file is missing or unusable.

## Key Files & Directories
- `kube.go`, `kube_test.go`.
