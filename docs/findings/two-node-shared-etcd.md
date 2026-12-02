# Two cilium-snap nodes sharing one etcd

> Agent-generated research summary, produced by an AI coding assistant
> while running the steps below on two disposable LXD VMs. Treat it as a
> well-evidenced starting point, not an authoritative spec. Claims marked
> INFERENCE were not directly observed. Check the cited file and line
> references before relying on a claim here.

Observed with cilium-snap 1.20.0 (Cilium commit 450c53145d) on two Ubuntu
24.04 VMs on one LXD bridge, joined as one k8s-snap v1.35.10 cluster
(node 1 control plane, node 2 worker, network feature disabled). Cilium
line references are against that commit. Repo references are against
this checkout.

Questions: how is the pod CIDR allocated and protected from overlap
when two agents share one etcd, and does pod to pod traffic work across
the two nodes?

Short answer: the claim guard works as documented, the CIDR is chosen by
hand, and cross-node traffic works only in VXLAN tunnel mode in this
lab. Native routing was dropped on the path between the VMs, and the
snap's wrapper has to be overridden to run tunnel mode.

## 1. Setup

Node 2 was joined with `k8s get-join-token <name> --worker` on node 1 and
`k8s join-cluster <token>` on node 2. The CNI plugin and config were
installed by hand as in k8s-apiserver-attach.md section 2.1.

Node 1 hosts the etcd. Its bind address was widened and the etcd
restarted:

    sudo snap set cilium-snap etcd-bind-address=0.0.0.0:2479
    sudo cilium-snap.setup-etcd --force

setup-etcd warns that the config has no TLS or authentication. As the
warning advises, node 1 was firewalled. The loopback accept is needed
or the local agent is blocked by the DROP:

    sudo iptables -I INPUT -p tcp --dport 2479 -s 127.0.0.1 -j ACCEPT
    sudo iptables -I INPUT -p tcp --dport 2479 -s <node2-ip> -j ACCEPT
    sudo iptables -A INPUT -p tcp --dport 2479 -j DROP

These rules are not persistent. On node 2 only `etcd-listen-url` was
pointed at node 1. setup-etcd is not run there, and the etcd snap is not
installed there.

## 2. Pod CIDR allocation

### 2.1 What the snap does

There is no allocator. The admin sets `ipv4-range` per node. The only
protection is cilium-ipam-reserve, which the wrapper runs before every
agent start (cilium-agent-wrapper:50). It takes an etcd lock
(cilium-ipam-reserve:133), reads every claim under
cilium-snap/ipam/claims/ (line 122), refuses to start on overlap with a
different node, and otherwise writes its own claim (line 124).

### 2.2 The refusal

Node 2 was first left on the default range 10.20.0.0/16, which node 1
already held. The agent never started. The log:

    cilium-ipam-reserve: ipv4-range=10.20.0.0/16 overlaps node 'cilium-k8s-lab'
    (etcd key cilium-snap/ipam/claims/cilium-k8s-lab=10.20.0.0/16) -- refusing to start

systemd restarted the service every few seconds (counter 4 within the
first minute), so a collision shows up as a crash loop, not a clean
stop.

### 2.3 Distinct ranges

The default of 10.20.0.0/16 is the whole /16, so only one node can use
the default. Node 1 kept it. Node 2 was given 10.21.0.0/16. After the
change both agents started and etcd held:

    cilium-snap/ipam/claims/cilium-k8s-lab   = 10.20.0.0/16
    cilium-snap/ipam/claims/cilium-k8s-lab2  = 10.21.0.0/16

Cilium's own node records are under cilium/state/nodes/v1/default/.
Both nodes appeared there, each with its InternalIP, the allocation CIDR
it owns and a CiliumInternalIP of 169.254.1.1.

The pods respected the split. A pod pinned to node 1 got 10.20.144.153.
A pod pinned to node 2 got 10.21.20.179.

native-routing-cidr was widened to 10.20.0.0/15 on both nodes while
testing native routing, so cross-node pod traffic would not be
masqueraded.

### 2.4 Limits of the guard

- It only compares claims in etcd. It does not know about overlap with
  the node network, the k8s pod CIDR (10.1.0.0/16 by default) or the
  service CIDR (10.152.183.0/24).
- Claims are not lease-bound (cilium-ipam-reserve header comment). A
  node that disappears holds its range until someone deletes the key.
- INFERENCE: the node records show 169.254.1.1 as CiliumInternalIP on
  both nodes. Under native routing that did no visible harm, but it is
  the same address on two nodes in one shared keyspace.

## 3. Cross-node traffic in native routing: dropped

With `enable-auto-direct-node-routes=true` on both nodes, each node
installed a route to the other's range, for example on node 2:
`10.20.0.0/16 via 10.90.90.131 dev enp5s0`. Both agents were healthy
and Cilium reported no drops. Pod to pod ping across nodes failed in
both directions, TCP too, and pod to internet worked.

Packet captures:

- On the sending node, the frame left enp5s0 with the correct source and
  destination MAC addresses (node 2's to node 1's) and the pod IPs
  unchanged.
- On the receiving node, enp5s0 saw nothing. `cilium-dbg monitor -t drop`
  was empty on both nodes.

So the frames were lost between the two VM interfaces, outside both
guests. Control tests from node 2, all with `tcpdump` on node 1:

| Source IP | Destination IP | Reached node 1 |
|---|---|---|
| a made up address in the pod range, 10.21.99.1 | node 1's own IP | Yes, and the reply came back |
| node 2's own IP | a foreign IP routed via node 1 | No |
| 10.21.99.1 | a foreign IP routed via node 1 | No |
| node 1 host | a pod IP on node 2 | Not seen at node 2 |

Source address spoofing is therefore not blocked. Frames whose
destination IP is not the peer's own address are not delivered, in
either direction.

INFERENCE: this fits a stateful filter on the LXD host that allows
replies to flows to a VM's own address and drops new flows to foreign
destinations. The reply that came back to 10.21.99.1 in the first row
supports that. The host rules could not be read with this lab's LXD
permissions, so the cause is not confirmed. The managed LXD bridge
has no network ACLs and an empty config.

## 4. Tunnel mode works

Encapsulation avoids the problem, since the outer packets are addressed
node to node. Two wrapper limits had to be handled.

1. Cilium 1.20 has no hybrid mode. `routing-mode=hybrid` exits with
   "invalid routing mode ... valid modes = {tunnel, native}"
   (pkg/option/config.go:2241).
2. The wrapper always passes `--local-router-ipv4=$LOCAL_ROUTER_IPV4`
   (cilium-agent-wrapper:87), and the agent refuses it in tunnel mode
   (daemon/cmd/daemon_main.go:1092: "Cannot specify local-router-ipv4 or
   local-router-ipv6 in tunnel mode."). The key cannot be blanked with
   `snap set`, since an empty value falls back to the default in the
   configure hook. A later empty flag through `extra-args` overrides it.

Configuration on both nodes:

    sudo snap set cilium-snap routing-mode=tunnel native-routing-cidr=10.20.0.0/15 \
                              enable-auto-direct-node-routes=false
    sudo snap set cilium-snap extra-args="--local-router-ipv4="

Effects seen:

- cilium_vxlan appears, `cilium-dbg status` shows Routing: Network:
  Tunnel [vxlan], and the kernel routes to the remote range point at
  cilium_host instead of the peer's address.
- The router address now comes out of the node's pod range
  (10.20.185.8 and 10.21.140.34 became the cilium_host addresses), so
  one pod address per node is used up.
- Existing endpoints and their labels were restored after the restart.

## 5. Results in tunnel mode

Pods pa (node 1, 10.20.144.153) and pb (node 2, 10.21.20.179), both
labelled by hand because of standalone-init-identity.md:

| Test | Result |
|---|---|
| pa to pb ping | 0% loss, about 0.7 ms |
| pb to pa ping | 0% loss, about 0.9 ms |
| pa to pb TCP, wget of an httpd on 8080 | returned the page |
| node 1 host to pb | 0% loss |
| pb to internet | 0% loss, masqueraded |

Wire capture on node 2 showed UDP 8472 between the node IPs 10.90.90.131
and 10.90.90.79, with the original pod IPs inside. The VXLAN network
identifier carried the source security identity (17372 for pa, 29141 for
pb), which is the identity allocated through the shared etcd.

## 6. Gaps

- The snap cannot run tunnel mode out of the box, because of the
  always-on `--local-router-ipv4`. INFERENCE: making that flag
  conditional on routing mode in the wrapper would fix it.
- Pod CIDR choice and the matching native-routing-cidr are manual. With
  several nodes the cidr must cover every node's range or cross-node
  traffic is masqueraded.
- Whether native routing works on another network is untested. The
  failure here is attributed to the lab bridge, which is INFERENCE.
- Every pod still needs a label for connectivity, see
  standalone-init-identity.md.
