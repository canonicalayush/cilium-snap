# Policy (`internal/policy/`)

## Overview
Validates and installs the static policy files that cilium-agent loads from `$SNAP_COMMON/policies`. The agent exits on a file it cannot parse, so files are checked first.

## Responsibilities
- `Validate`: file name rules, YAML, kind, and `CiliumNetworkPolicy.Parse`, mirroring the agent watcher.
- `Install` (atomic rename from a `.<name>.yaml.tmp` the agent ignores), `Remove`, `List`.
- `Quarantine`: move files the agent would load but cannot parse to `$SNAP_COMMON/policies-rejected`.

## Key Files & Directories
- `policy.go`, `policy_test.go`.
