# Tests Directory (`tests/`)

## Overview
Houses the automated test suites for the `cilium-snap` package.


## Directories
- `smoke/`: End-to-end smoke suite that installs the built snap and exercises the agent, the external etcd snap, the CNI plugin and real pod traffic on a live host.
- `e2e/`: Two-node scenario (`two-node.sh`) driving two k8s-snap VMs: IPAM carving, label sync, cross-node traffic, policy, GC and the switch to kubernetes mode.
