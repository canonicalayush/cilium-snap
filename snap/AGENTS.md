# Snapcraft Directory (`snap/`)

## Overview
Contains the core Snapcraft packaging configuration and lifecycle logic for `cilium-snap`.

## Responsibilities
- Define the snap package specification, architecture targets, confinement, parts, and daemon services in `snapcraft.yaml`.
- Handle snap configuration and initialization via lifecycle hooks in `hooks/`.

## Key Files & Directories
- `snapcraft.yaml`: Main snap recipe defining parts (`build-deps`, `cilium`, `cni-plugins`, `llvm`, `runtime-deps`, `cilium-scripts`, `ciliumd`), daemons, and apps.
- `hooks/`: Snap hooks (`install`, `configure`, `remove`) managing environment configuration and initialization.
- Wrappers, `lib.sh` and defaults live in `../cilium/`; the Go helper in `../ciliumd/`.
