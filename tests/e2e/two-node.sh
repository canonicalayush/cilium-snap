#!/bin/bash
# Two-node end-to-end scenario on two k8s-snap machines bootstrapped with
# `network.enabled=false` (node 1 = control plane, node 2 = joined worker).
#
#   NODE1_EXEC='lxc exec k8s-1 --' NODE2_EXEC='lxc exec k8s-2 --' \
#   SNAP_FILE=./cilium-snap_*.snap E2E_POD_CIDR=100.64.0.0/16 tests/e2e/two-node.sh
#
# Inputs (environment):
#   NODE1_EXEC, NODE2_EXEC  command prefix that runs a command as root on the node
#   SNAP_FILE               built cilium-snap .snap file (streamed over the prefix's stdin)
#   E2E_POD_CIDR            pod CIDR for the carver (default 100.64.0.0/16: a lab bridge ACL
#                           may reject private ranges outside its own subnet)
#   ETCD_ALLOWED_CIDRS      CIDRs allowed to reach node 1's etcd (default: node 2's address)
#   E2E_SERVER_IMAGE, E2E_CLIENT_IMAGE   pod images
#
# Needs jq on the machine running the script. Exits non-zero at the first
# failure and names the stage.
set -Eeuo pipefail

: "${NODE1_EXEC:?set NODE1_EXEC, e.g. 'lxc exec k8s-1 --'}"
: "${NODE2_EXEC:?set NODE2_EXEC, e.g. 'lxc exec k8s-2 --'}"
: "${SNAP_FILE:?set SNAP_FILE to the built cilium-snap .snap}"
E2E_POD_CIDR="${E2E_POD_CIDR:-100.64.0.0/16}"
E2E_SERVER_IMAGE="${E2E_SERVER_IMAGE:-nginx:stable-alpine}"
E2E_CLIENT_IMAGE="${E2E_CLIENT_IMAGE:-busybox:stable}"
CTL=cilium-snap.ciliumctl
POLICY=e2e-allow-a-to-b

read -ra N1 <<< "$NODE1_EXEC"
read -ra N2 <<< "$NODE2_EXEC"
n1() { "${N1[@]}" "$@"; }
n2() { "${N2[@]}" "$@"; }
k1() { n1 k8s kubectl "$@"; }

STAGE=start
trap 'echo "e2e FAILED at stage: $STAGE" >&2' ERR
stage() { STAGE="$1"; echo "=== $STAGE"; }
die() { echo "e2e FAILED at stage '$STAGE': $*" >&2; exit 1; }

# wait_for <timeout-seconds> <description> <command...>
wait_for() {
  local timeout="$1" desc="$2" deadline
  shift 2
  deadline=$((SECONDS + timeout))
  until "$@" >/dev/null 2>&1; do
    [ "$SECONDS" -lt "$deadline" ] || die "timed out after ${timeout}s waiting for: $desc"
    sleep 3
  done
  echo "ok: $desc"
}

host_ip() {
  "$@" ip -4 route get 1.1.1.1 | awk '{for (i = 1; i < NF; i++) if ($i == "src") {print $(i + 1); exit}}'
}

# ip_in_cidr <ip> <cidr>
ip_in_cidr() {
  local a b c d base mask ip net
  IFS=. read -r a b c d <<< "$1"
  ip=$(((a << 24) | (b << 16) | (c << 8) | d))
  IFS=. read -r a b c d <<< "${2%/*}"
  net=$(((a << 24) | (b << 16) | (c << 8) | d))
  mask=$(((0xFFFFFFFF << (32 - ${2#*/})) & 0xFFFFFFFF))
  base=$((net & mask))
  [ $((ip & mask)) -eq "$base" ]
}

pod_ip() { k1 get pod "$1" -o jsonpath='{.status.podIP}'; }
# reaches <pod> <url>: wget from inside the pod succeeds.
reaches() { k1 exec "$1" -- wget -q -O /dev/null -T 3 "$2"; }
denied() { ! reaches "$1" "$2"; }
agent_ok() { [ "$("$@" cilium-snap.cilium-dbg status -o json | jq -r .cilium.state)" = Ok ]; }
# podcidr_is <node> <cidr>: the CiliumNode carries the claimed block.
podcidr_is() { [ "$(k1 get ciliumnode "$1" -o jsonpath='{.spec.ipam.podCIDRs[0]}')" = "$2" ]; }

# no_init_endpoints reports whether no endpoint is still reserved:init. It is
# polled, not asserted once: label sync clears reserved:init asynchronously
# (event-driven with a 30s fallback tick), so a Ready pod may lag briefly.
no_init_endpoints() {
  local exec_prefix=("$@") count
  count="$("${exec_prefix[@]}" cilium-snap.cilium-dbg endpoint list -o json |
    jq '[.[].status.labels["security-relevant"][]? | select(. == "reserved:init")] | length')" || return 1
  [ "$count" = 0 ]
}

deploy_pods() {
  local node1 node2
  node1="$(n1 $CTL node-name)"
  node2="$(n2 $CTL node-name)"
  if [ -z "$node1" ] || [ -z "$node2" ] || [ "$node1" = "$node2" ]; then
    die "invalid node names: '$node1' / '$node2'"
  fi
  k1 apply -f - <<YAML
apiVersion: v1
kind: Pod
metadata: {name: e2e-a, labels: {app: e2e-a}}
spec:
  nodeName: $node1
  containers: [{name: c, image: $E2E_CLIENT_IMAGE, command: [sleep, "3600"]}]
---
apiVersion: v1
kind: Pod
metadata: {name: e2e-c, labels: {app: e2e-c}}
spec:
  nodeName: $node1
  containers: [{name: c, image: $E2E_CLIENT_IMAGE, command: [sleep, "3600"]}]
---
apiVersion: v1
kind: Pod
metadata: {name: e2e-b, labels: {app: e2e-b}}
spec:
  nodeName: $node2
  containers:
  - name: c
    image: $E2E_SERVER_IMAGE
    readinessProbe:
      tcpSocket: {port: 80}
      periodSeconds: 1
YAML
  k1 wait --for=condition=Ready pod/e2e-a pod/e2e-b pod/e2e-c --timeout=300s
}

delete_pods() {
  k1 delete pod e2e-a e2e-b e2e-c --ignore-not-found --wait=true --timeout=120s
}

assert_connectivity() {
  local a b
  a="$(pod_ip e2e-a)"
  b="$(pod_ip e2e-b)"
  [ -n "$a" ] || die "e2e-a has no IP"
  [ -n "$b" ] || die "e2e-b has no IP"
  k1 exec e2e-a -- ping -c 3 -W 3 "$b"
  reaches e2e-a "http://$b"
  n1 curl -sf --max-time 5 -o /dev/null "http://$b" # host -> remote pod
  n2 ping -c 3 -W 3 "$a"                            # host -> remote pod
  k1 exec e2e-a -- ping -c 3 -W 3 "$NODE2_IP"       # pod egress (masqueraded)
}

NODE1_IP="$(host_ip "${N1[@]}")"
NODE2_IP="$(host_ip "${N2[@]}")"
ETCD_ALLOWED_CIDRS="${ETCD_ALLOWED_CIDRS:-$NODE2_IP/32}"

stage "install snaps"
for node in 1 2; do
  exec_fn="n$node"
  # Pipe, not < redirect: lxc exec does not forward a regular-file stdin to
  # the remote command, so the snap install would receive an empty file.
  # shellcheck disable=SC2002
  cat "$SNAP_FILE" | "$exec_fn" sh -c 'cat > /tmp/cilium-snap.snap'
  "$exec_fn" snap install --dangerous --classic /tmp/cilium-snap.snap
done

stage "node 1: etcd, IPAM pool, CNI"
n1 snap install etcd
n1 snap set cilium-snap "pod-cidr=$E2E_POD_CIDR" "etcd-bind-address=$NODE1_IP:2479" \
  "etcd-listen-url=http://$NODE1_IP:2479" "etcd-allowed-cidrs=$ETCD_ALLOWED_CIDRS"
n1 cilium-snap.setup-etcd --force
n1 cilium-snap.install-cni
n1 snap restart cilium-snap

stage "node 2: remote etcd, CNI"
n2 snap set cilium-snap "etcd-listen-url=http://$NODE1_IP:2479"
n2 cilium-snap.install-cni
n2 snap restart cilium-snap

stage "distinct per-node CIDRs"
wait_for 180 "node 1 claim" n1 $CTL ipam show --field node-cidr
wait_for 180 "node 2 claim" n2 $CTL ipam show --field node-cidr
CIDR1="$(n1 $CTL ipam show --field node-cidr)"
CIDR2="$(n2 $CTL ipam show --field node-cidr)"
[ "$CIDR1" != "$CIDR2" ] || die "both nodes claimed $CIDR1"
ip_in_cidr "${CIDR1%/*}" "$E2E_POD_CIDR" || die "$CIDR1 is outside $E2E_POD_CIDR"
ip_in_cidr "${CIDR2%/*}" "$E2E_POD_CIDR" || die "$CIDR2 is outside $E2E_POD_CIDR"
echo "ok: node 1 $CIDR1, node 2 $CIDR2 (pool $E2E_POD_CIDR)"

stage "nodes Ready, pods labelled and running"
k1 wait --for=condition=Ready node --all --timeout=300s
deploy_pods
wait_for 90 "node 1 endpoints labelled" no_init_endpoints "${N1[@]}"
wait_for 90 "node 2 endpoints labelled" no_init_endpoints "${N2[@]}"
ip_in_cidr "$(pod_ip e2e-a)" "$CIDR1" || die "e2e-a IP outside node 1 block $CIDR1"
ip_in_cidr "$(pod_ip e2e-b)" "$CIDR2" || die "e2e-b IP outside node 2 block $CIDR2"

stage "cross-node traffic"
assert_connectivity

stage "CCNP enforcement (ciliumctl policy)"
POLICY_YAML="$(cat <<YAML
apiVersion: cilium.io/v2
kind: CiliumClusterwideNetworkPolicy
metadata:
  name: $POLICY
spec:
  endpointSelector:
    matchLabels:
      app: e2e-b
  ingress:
    - fromEndpoints:
        - matchLabels:
            app: e2e-a
YAML
)"
for node in 1 2; do
  "n$node" sh -c "cat > /tmp/$POLICY.yaml" <<< "$POLICY_YAML"
  "n$node" $CTL policy install "/tmp/$POLICY.yaml"
done
B_IP="$(pod_ip e2e-b)"
wait_for 90 "e2e-c is denied" denied e2e-c "http://$B_IP"
reaches e2e-a "http://$B_IP"
for node in 1 2; do "n$node" $CTL policy remove "$POLICY"; done
wait_for 90 "e2e-c reaches e2e-b again" k1 exec e2e-c -- wget -q -O /dev/null -T 3 "http://$B_IP"

stage "GC of a dead node"
NODE2_NAME="$(k1 get pod e2e-b -o jsonpath='{.spec.nodeName}')"
n2 snap stop cilium-snap.cilium-agent cilium-snap.ciliumd
n1 env "ETCDCTL_ENDPOINTS=http://$NODE1_IP:2479" etcd.etcdctl del --prefix "cilium/state/nodes/v1/default/$NODE2_NAME"
n1 $CTL gc --once
n1 $CTL gc --once
if n1 $CTL ipam show --node "$NODE2_NAME" --field node-cidr; then die "claim of $NODE2_NAME survived two GC rounds"; fi
n2 snap start cilium-snap.cilium-agent cilium-snap.ciliumd
wait_for 180 "node 2 re-claims a block" n2 $CTL ipam show --field node-cidr
wait_for 180 "node 2 agent Ok" agent_ok "${N2[@]}"

stage "switch to kubernetes mode"
delete_pods
n1 cilium-snap.setup-k8s
K8S_KUBECONFIG=/var/snap/cilium-snap/common/k8s.kubeconfig
n1 cat "$K8S_KUBECONFIG" | n2 sh -c "mkdir -p /var/snap/cilium-snap/common && umask 077 && cat > '$K8S_KUBECONFIG'"
n1 snap set cilium-snap mode=kubernetes "k8s-kubeconfig=$K8S_KUBECONFIG"
n2 snap set cilium-snap mode=kubernetes "k8s-kubeconfig=$K8S_KUBECONFIG"
CIDR1="$(n1 $CTL ipam show --field node-cidr)"
CIDR2="$(n2 $CTL ipam show --field node-cidr)"
NODE1_NAME="$(n1 $CTL node-name)"
NODE2_NAME="$(n2 $CTL node-name)"
wait_for 300 "CiliumNode $NODE1_NAME has podCIDRs $CIDR1" podcidr_is "$NODE1_NAME" "$CIDR1"
wait_for 300 "CiliumNode $NODE2_NAME has podCIDRs $CIDR2" podcidr_is "$NODE2_NAME" "$CIDR2"
wait_for 180 "node 1 agent Ok" agent_ok "${N1[@]}"
wait_for 180 "node 2 agent Ok" agent_ok "${N2[@]}"
deploy_pods
assert_connectivity

stage "CNP enforcement (kubectl)"
B_IP="$(pod_ip e2e-b)"
reaches e2e-c "http://$B_IP"
k1 apply -f - <<YAML
apiVersion: cilium.io/v2
kind: CiliumNetworkPolicy
metadata:
  name: $POLICY
  namespace: default
spec:
  endpointSelector:
    matchLabels:
      app: e2e-b
  ingress:
    - fromEndpoints:
        - matchLabels:
            app: e2e-a
YAML
wait_for 90 "e2e-c is denied" denied e2e-c "http://$B_IP"
reaches e2e-a "http://$B_IP"
k1 delete ciliumnetworkpolicy "$POLICY"
wait_for 90 "e2e-c reaches e2e-b again" reaches e2e-c "http://$B_IP"
stage "cleanup"
delete_pods
echo "e2e PASSED"
