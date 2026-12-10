# Labels (`internal/labels/`)

## Overview
Derives the identity labels cilium would give a pod, using cilium's own label sanitising and filtering.

## Responsibilities
- `PodIdentityLabels`: `SanitizePodLabels` + `labelsfilter.Filter`, sorted `source:key=value` strings. Only the `kubernetes.io/metadata.name` namespace label and no named-port labels (the kubelet cannot read namespaces), so `io.cilium.k8s.namespace.labels.<key>` policy selectors do not match: namespace-label-based policy is unsupported in standalone mode.
- `labelsfilter.ParseLabelPrefixCfg` must be called once by the process before use; `PodIdentityLabels` errors on an empty filtered identity instead of returning one silently.

## Key Files & Directories
- `labels.go`, `labels_test.go`.
