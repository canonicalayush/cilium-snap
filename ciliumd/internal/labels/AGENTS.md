# Labels (`internal/labels/`)

## Overview
Derives the identity labels cilium would give a pod, using cilium's own label sanitising and filtering.

## Responsibilities
- `PodIdentityLabels`: `SanitizePodLabels` + `labelsfilter.Filter`, sorted `source:key=value` strings. Only the `kubernetes.io/metadata.name` namespace label and no named-port labels (the kubelet cannot read namespaces).
- `labelsfilter.ParseLabelPrefixCfg` must be called once by the process before use.

## Key Files & Directories
- `labels.go`, `labels_test.go`.
