# Cilium Runtime Assets (`cilium/`)

## Overview
Everything the snap runs at runtime that is not an upstream binary: wrapper scripts, the shared shell library, configuration defaults and the manifests for kubernetes mode. The `cilium-scripts` part in `snap/snapcraft.yaml` installs this directory as `$SNAP/cilium`.

## Responsibilities
- `lib.sh`: Sourced shell library. Functions are named `cilium::<category>::<name>` and each is preceded by a comment block with a one-line description and an `# Example:` line (k8s-snap convention). Anything beyond process setup (IPAM, label sync, GC, policy) belongs in `ciliumd/`, not here.
- `defaults.env`: Shipped defaults for every `snap set` key. The configure hook renders the effective values into `$SNAP_DATA/config.env`; `cilium::common::setup_env` sources both.
- `wrappers/`: Thin entrypoints (`. lib.sh; setup_env; wait; exec`).
- `manifests/`: RBAC and (at build time) CRDs applied by `setup-k8s`.

## Key Files & Directories
- `lib.sh`, `defaults.env`
- `wrappers/services/` and `wrappers/commands/`
- `manifests/`
