# Attaching cilium-snap to a k8s-snap kube-apiserver

> Agent-generated research summary, produced by an AI coding assistant
> while running the steps below on disposable LXD VMs. Treat it as a
> well-evidenced starting point, not an authoritative spec. Claims marked
> INFERENCE were not directly observed. Check the cited file and line
> references before relying on a claim here.

Observed on Ubuntu 24.04 VMs with k8s-snap v1.35.10 (channel
1.35-classic/stable, rev 5832) and cilium-snap 1.20.0 built from Cilium
commit 450c53145d. Cilium line references below are against that commit.
Repo references are against this checkout.

The question: can the standalone cilium-snap agent be pointed at the
kube-apiserver of a Kubernetes cluster that has its own network feature
disabled, with no change to the snap?

Short answer: the agent connects with only an `extra-args` override, but
it then needs two things that nothing in the snap supplies, the Cilium
CRDs and a per-node pod CIDR. A related problem, pods stuck in
reserved:init, is covered in standalone-init-identity.md.

Scope: the CRD and pod CIDR steps below apply only when the agent is
attached to the apiserver. In standalone mode, the snap's default, the
agent registers no CRDs and needs no CiliumNode. The two node lab ran
standalone, with no cilium.io CRDs in the cluster, and its pod to pod
results in two-node-shared-etcd.md did not use these steps.

## 1. Test layout

| Item | Value |
|---|---|
| Kubernetes | k8s-snap, bootstrapped with only the network feature disabled |
| Datastore | etcd (k8s-snap's own, TLS and client certs required) |
| Pod network | cilium-snap agent, cluster-pool IPAM, kvstore identities |
| Cilium kvstore | separate etcd snap on 127.0.0.1:2479 |

Bootstrap used the config on stdin:

    sudo k8s bootstrap --file - <<'EOF'
    cluster-config:
      network:
        enabled: false
    EOF

The interactive prompt cannot do this. An empty answer selects the
default set (network, dns, gateway, local-storage), and a typed answer
must be a valid feature name, so there is no way to answer "none".
Selecting gateway or ingress without network is rejected by the config
validator (k8sd pkg/k8sd/types/cluster_config_validate.go).

## 2. Network disabled leaves the node NotReady

With the network feature off, k8s-snap installs the CNI binaries under
/opt/cni/bin but writes no CNI config. containerd reports
NetworkReady=false, the kubelet sets the node condition Ready=False
(NetworkPluginNotReady), and the node carries the
node.kubernetes.io/not-ready:NoSchedule taint.

k8s-snap also starts kube-proxy when the network feature is off. With
the feature on, Cilium replaces it.

### 2.1 Installing the CNI by hand

snap/local/bin/install-cni does two things, both reproducible without
the snap installed:

1. Copy cilium-cni to the host. The binary is inside the .snap file:

       unsquashfs -d ~/cilium-extract ./cilium-snap_1.20.0_amd64.snap opt/cni/bin
       sudo install -m 0755 ~/cilium-extract/opt/cni/bin/cilium-cni /opt/cni/bin/

   The other three plugins (host-local, loopback, portmap) already
   exist from k8s-snap. install-cni overwrites them, which is not
   needed.

2. Write /etc/cni/net.d/05-cilium.conflist with cilium-cni followed by
   portmap (the same JSON install-cni writes).

The node becomes Ready as soon as the config file exists, even with no
agent running. Pod sandboxes then fail: with no agent the pod stays in
ContainerCreating with no IP, because cilium-cni cannot reach
/var/run/cilium/cilium.sock. So the config file only answers the
kubelet's question, the agent does the work.

## 3. The etcd port conflict

k8s-snap's etcd listens on 127.0.0.1:2379 and the node IP on 2379 and
2380. cilium-snap defaults to http://127.0.0.1:2379
(snap/local/etc/defaults.env), so a second etcd must move.

Fix used: set both keys, then run setup-etcd.

    sudo snap set cilium-snap etcd-listen-url=http://127.0.0.1:2479 \
                              etcd-bind-address=127.0.0.1:2479
    sudo cilium-snap.setup-etcd

The etcd snap's own peer port, 127.0.0.1:2380, does not clash because
the k8s etcd binds its peer port to the node IP only.

A freshly installed etcd snap with no config file does not start, and
does not fall back to defaults. It deactivates with a message that no
config was found. setup-etcd writes the file and starts the service.

### 3.1 Why not share the k8s etcd

It is not usable as is. The k8s etcd args (/var/snap/k8s/common/args/etcd)
set client-cert-auth=true with HTTPS only listeners. Plain HTTP on 2379
returned an empty reply and HTTPS without a client cert was reset at the
handshake.

cilium-snap assumes a plain HTTP, unauthenticated etcd in two places:

- The wrapper passes only etcd.address=HOST:PORT
  (snap/local/bin/cilium-agent-wrapper:80-81). No TLS settings.
- cilium-ipam-reserve hard-codes http://HOST:PORT
  (snap/local/bin/cilium-ipam-reserve:52) and passes no certificates to
  etcdctl.

Sharing would need a Cilium etcd config file passed through
`--kvstore-opt etcd.config=` and a TLS-capable cilium-ipam-reserve.
INFERENCE: it would also put Cilium's continuous heartbeat writes on
the cluster's source of truth, which is a reason to avoid it.

### 3.2 What the failure looked like

With the agent left on 127.0.0.1:2379 against the k8s etcd:

1. The wrapper's TCP wait passes, since the port accepts connections
   (cilium-agent-wrapper:38).
2. cilium-ipam-reserve runs `timeout 10 etcdctl ... lock`
   (cilium-ipam-reserve:133). etcdctl speaks HTTP to a TLS port and
   hangs.
3. timeout kills it, exit status 124, and the wrapper's `set -e` ends
   the service. systemd restarted it every 15 seconds (restart counter
   reached 16 in the observed log).

The snap log shows only systemd lines with `status=124/n/a`, no wrapper
message. INFERENCE: the 10 second run time per cycle matches the lock
call, the log does not name it.

## 4. Attaching the agent to the apiserver

The wrapper hard-codes `--enable-k8s=false` (cilium-agent-wrapper:79)
and appends $EXTRA_ARGS last (cilium-agent-wrapper:113). Later flags
win, so no repo change is needed:

    sudo snap set cilium-snap extra-args="--enable-k8s=true --k8s-kubeconfig-path=/etc/kubernetes/admin.conf"

The agent runs as root, so the root-only admin.conf is readable. Revert
with `sudo snap unset cilium-snap extra-args`. The configure hook
re-renders config.env and restarts the agent on either change.

Agent log after the change:

1. Establishing connection to apiserver https://127.0.0.1:6443, then
   Connected to apiserver.
2. Waiting until all Cilium CRDs are available, then
   "Still waiting for Cilium Operator to register CRDs" every second
   (pkg/k8s/synced/crd.go:204 and :236).

The agent never finishes starting. cilium-dbg cannot reach the socket,
and new pod sandboxes fail exactly as in section 2.1, because
cilium-cni needs the agent socket.

## 5. What the agent needs that the snap does not provide

### 5.1 The CRDs

In Kubernetes mode the agent waits for the CRDs to exist. The operator
normally registers them, and this snap ships no operator. The manifests
are in the Cilium source under pkg/k8s/apis/cilium.io/client/crds/v2 and
v2alpha1. At v1.20.0 that is 22 files, which must match the built
commit. Applying them with kubectl is enough to pass this wait.

### 5.2 The pod CIDR

After the CRDs, the agent creates its CiliumNode ("Successfully created
CiliumNode resource") and then waits with "required IPv4 PodCIDR not
available" (pkg/node/sync/local_node_sync_wait.go:27). With cluster-pool
IPAM the operator fills spec.ipam.podCIDRs. With no operator, patching
the CiliumNode by hand releases the wait:

    kubectl patch ciliumnode <node> --type merge \
      -p '{"spec":{"ipam":{"podCIDRs":["10.20.0.0/16"]}}}'

The agent does not take its own `--ipv4-range` for this in Kubernetes
mode.

### 5.3 Result

This part was run on a first test machine that has since been removed,
using the same snap and the same two manual steps. After both, cilium-dbg
reported Kubernetes: Ok 1.35, pods received addresses from the agent's
range, CiliumEndpoints appeared for each pod with non-reserved
identities (16042 and 48303), and pod to pod ping worked on one node.
The output was recorded in the session but not re-run on the later
machines.

## 6. Gaps

- No operator means no automatic CRD registration and no per-node pod
  CIDR. Both are one-time manual steps here, and the CIDR step repeats
  for every node.
- INFERENCE: a documented apiserver mode could ship the CRDs with the
  snap and a small CiliumNode PodCIDR writer, or document the two
  manual steps. Either is a packaging decision, not tested.
- The wrapper's `--enable-k8s=false` and the identity mode are
  deliberate for standalone use (architecture.md). Attaching to an
  apiserver is an override, not a supported mode.
