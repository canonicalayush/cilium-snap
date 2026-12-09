# ciliumd

## Overview
Go module (`github.com/canonical/cilium-snap/ciliumd`) holding the logic of the cilium snap that does not belong in bash: per-node pod CIDR claims in etcd, pod label sync to cilium-agent, garbage collection without cilium-operator, static policy validation, and Kubernetes-mode CiliumNode pod CIDRs. Built into `$SNAP/bin/ciliumd` by the `ciliumd` snapcraft part; the `ciliumctl` app and the `ciliumd` daemon are wrappers around it.

## Responsibilities
- Keep `cmd/ciliumd` thin; logic lives in `internal/` packages that are unit tested against `store.Fake` and fake clients.
- Import cilium v1.20.0 packages only for label, policy and CRD semantics (`pkg/labelsfilter`, `pkg/k8s/utils`, `pkg/k8s/apis/cilium.io/v2`); pin versions to the cilium v1.20.0 `go.mod`.
- Build with `CGO_ENABLED=0 go build -trimpath ./cmd/ciliumd`; CI runs `gofmt -l`, `go vet ./...` and `go test ./...`.

## Key Files & Directories
- `cmd/ciliumd/`: cobra CLI (`node-name`, `ipam`, `run`, `gc`, `policy`).
- `internal/`: one package per concern (see each `AGENTS.md`).
- `go.mod`, `go.sum`: dependencies; `.gitignore` excludes the built binary.
