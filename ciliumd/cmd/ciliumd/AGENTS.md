# ciliumd CLI (`cmd/ciliumd/`)

## Overview
Entrypoint of the `ciliumd` binary: cobra command tree and glue between configuration, the etcd store and the `internal/` packages.

## Responsibilities
- `main.go`: root command, config loading, `node-name`; errors print as `ciliumd: <error>` and exit 1.
- `ipam.go`: `ipam init|claim|release|show` (30s timeout per command).
- `run.go`: `run` (label sync or Kubernetes-mode loop, plus GC ticker) and `gc [--once]`.
- `policy.go`: `policy validate|install|remove|list|quarantine`.

## Key Files & Directories
- `main.go`, `ipam.go`, `run.go`, `policy.go`.
