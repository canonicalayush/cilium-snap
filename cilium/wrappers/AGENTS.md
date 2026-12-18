# Wrappers (`cilium/wrappers/`)

## Overview
Entrypoints referenced by `apps:` in `snap/snapcraft.yaml`. Each is a short script: `#!/bin/bash -eu`, source `$SNAP/cilium/lib.sh`, call `cilium::common::setup_env`, do the preconditions, `exec` the real binary.

## Key Files & Directories
- `services/`: Daemon wrappers (`cilium-agent`, `ciliumd`).
- `commands/`: One-shot and CLI wrappers (`install-cni`, `setup-etcd`, `setup-k8s`, `ciliumctl`).

## Conventions
- No logic that can live in `lib.sh` or `ciliumd`; flag assembly for `cilium-agent` is the one exception.
- Files have no extension; CI selects them by shebang for `bash -n` and ShellCheck.
