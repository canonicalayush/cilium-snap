# Testing

tests/smoke/ is a bash suite that installs the built snap on a real host
and exercises the agent, etcd, the CNI plugin, and real pod traffic. It
needs root, a real kernel, and a free loopback etcd port (2479), so run it in a
VM or CI, not nested inside a container.

## Running locally

```bash
sudo tests/smoke/run.sh                              # against an installed snap
sudo tests/smoke/run.sh --snap ./cilium-snap_*.snap   # install first
sudo tests/smoke/run.sh --filter connectivity         # only matching cases
sudo tests/smoke/run.sh --list                        # list cases
sudo tests/smoke/run.sh --reset-etcd                  # wipe etcd state first
```

Requires jq, ip, ping, pgrep, snap, systemctl, findmnt, mountpoint and
iptables-save on PATH.

## Running in a Multipass VM

```bash
tests/smoke/run-multipass.sh --create --snap ./cilium-snap_*.snap
tests/smoke/run-multipass.sh --vm cilium-snap-smoke        # reuse
tests/smoke/run-multipass.sh --vm scratch --create --delete  # throwaway
```

## Suite structure

- lib/harness.sh: test registration, assertions, polling, output helpers.
- lib/snap.sh: knowledge specific to this snap, app and service names,
  config lookups, cilium-dbg JSON accessors, CNI and endpoint helpers.
- cases/: one file per concern, run in filename order.

  - 10-packaging.sh: packaging and bundled binaries.
  - 20-services.sh: daemon units, state directories, logs.
  - 30-etcd.sh: external kvstore health and node state.
  - 40-agent.sh: standalone agent configuration, IPAM claims and carving,
    overlap rejection, controller health.
  - 50-datapath.sh: mounts, pinned BPF maps, datapath compilation.
  - 60-cni.sh: install-cni output, non-destructive install/remove and the
    CNI handshake.
  - 70-connectivity.sh: real traffic through CNI network namespaces.
  - 80-configuration.sh: snap set plumbing and restart behaviour.
  - 90-lifecycle.sh: restart recovery for the agent, etcd, and the snap.

## Unit tests

`ciliumd/` has Go unit tests (IPAM carver, label derivation, reconcile
decisions, GC rounds, policy validation, kubernetes-mode patching) running
against an in-memory store and a fake agent client:

```bash
cd ciliumd && go vet ./... && go test ./...
```

## Two-node end-to-end

tests/e2e/two-node.sh drives two k8s-snap machines bootstrapped with
`network.enabled=false` (node 1 control plane, node 2 worker), for example
LXD VMs:

```bash
NODE1_EXEC='lxc exec k8s-1 --' NODE2_EXEC='lxc exec k8s-2 --' \
  SNAP_FILE=./cilium-snap_*.snap E2E_POD_CIDR=100.64.0.0/16 tests/e2e/two-node.sh
```

Stages: install, distinct per-node CIDRs, pods Ready with no manual labels,
cross-node ping/curl/host/egress, CCNP enforcement via `ciliumctl policy`,
GC of a dead node's claim, then the switch to `mode=kubernetes`
(`setup-k8s`, CiliumNode podCIDRs, traffic, CNP enforcement). It exits
non-zero at the first failure and names the stage. Use a `100.64.0.0/16`-style
pod CIDR if the lab bridge ACL rejects private ranges outside its subnet.
Standalone label sync uses kubelet's native `/etc/kubernetes/kubelet.conf`
credentials and needs no `setup-k8s`; Kubernetes mode uses the dedicated
`kube-system/cilium-snap` ServiceAccount kubeconfig rendered by `setup-k8s`.

## Writing a new case

- Name the function `test_<behaviour>`, one observable contract per case.
- Fail through the assertion helpers in lib/harness.sh. Call `skip` when
  a precondition does not exist on the host.
- Put cleanup in an EXIT trap, cases run in subshells so RETURN never
  fires.
- Prefix any network namespace with the shared smoke namespace prefix so
  teardown can reclaim it.

## CI workflows

lint.yaml runs on every PR and push to main: bash syntax checks (files
selected by shebang) and ShellCheck, gofmt/go vet/go test for ciliumd,
yamllint against snapcraft.yaml and .github/, codespell, and a line-ending
and trailing-whitespace check.

smoke-tests.yaml runs on PRs: builds the snap with Snapcraft and LXD,
installs it on a fresh runner, and runs the smoke suite as root. On
failure it collects service status, cilium-dbg status, and the agent and
etcd journal logs.
