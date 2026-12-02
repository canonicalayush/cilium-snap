# Experiment: pod to pod networking across two nodes

> This experiment was led by an AI coding assistant working with an
> engineer in a shared terminal, and the assistant wrote this report.
> The cited findings under docs/findings/ hold the evidence with source
> references. This report tells the story in order, including the
> attempts that failed.

**The steps were done manually.** The repo ships helper scripts
(`install-cni`, `setup-etcd`, the wrapper, the smoke suite under
tests/smoke/) that cover parts of this ground. We ran the steps by hand
anyway, one command at a time, so each one could be seen and understood,
and we did not run the smoke suite. Section 8 lists which pieces were
done how.

## 1. Goal

1. Install k8s-snap with its own network feature disabled.
2. Attach cilium-snap to that cluster by way of its kube-apiserver.
3. Bring up a second node on the same cilium etcd and see how pod CIDRs
   are allocated so they do not clash.
4. Test pod to pod traffic across the two nodes.

## 2. Environment

| Item | Value |
|---|---|
| Machines | LXD VMs, 4 vCPU, 8 GiB, Ubuntu 24.04 |
| Kubernetes | k8s-snap v1.35.10, channel 1.35-classic/stable |
| cilium-snap | 1.20.0, built from Cilium commit 450c53145d |
| Build | `snapcraft pack --use-lxd` run on the first VM |
| Machines | a first VM, since removed, then a two node lab: cilium-k8s-lab (node 1, control plane) and cilium-k8s-lab2 (node 2, worker) |

## 3. First machine: bootstrap, CNI, apiserver attach

### 3.1 Bootstrap with the network feature off

The interactive `k8s bootstrap` prompt cannot express "no features":
an empty answer takes the default set, which includes network, and a
typed answer must be a real feature name. We bootstrapped with a config
on stdin instead:

    sudo k8s bootstrap --file - <<'EOF'
    cluster-config:
      network:
        enabled: false
    EOF

The node came up NotReady. k8s-snap installs the CNI binaries but
writes no CNI config, so containerd reports the network as not ready.
It also starts kube-proxy when the network feature is off.

### 3.2 CNI installed by hand

We did not use `cilium-snap.install-cni` on the two node lab. We
unpacked cilium-cni from the .snap with `unsquashfs`, copied it to
/opt/cni/bin, and wrote the two plugin conflist (cilium-cni, then
portmap) with a heredoc. The node went Ready as soon as the file
existed. A test pod then stayed in ContainerCreating with no IP,
because no agent was running for the plugin to talk to.

### 3.3 The etcd port clash, and a crash loop

k8s-snap's etcd owns 127.0.0.1:2379 and cilium-snap defaults to the
same address, so cilium's etcd had to move. First attempt: leave the
agent on 2379. The agent never started. systemd restarted it every 15
seconds, status 124 (the exit code of `timeout`), and the log showed
only systemd lines. Reading cilium-ipam-reserve explained it: it
speaks plain HTTP to k8s-snap's TLS-only etcd, and the `etcdctl lock`
call hangs until its 10 second timeout kills it.

Moving cilium's etcd to port 2479 with `setup-etcd` fixed it. Sharing
the k8s etcd would need TLS support in the wrapper and in
cilium-ipam-reserve, and was not attempted.

### 3.4 Attaching to the apiserver

`extra-args` is appended last in the wrapper, so it overrides the
hard-coded `--enable-k8s=false`:

    sudo snap set cilium-snap extra-args="--enable-k8s=true --k8s-kubeconfig-path=/etc/kubernetes/admin.conf"

The agent connected, then sat in "Still waiting for Cilium Operator to
register CRDs" and never finished starting. Two things the missing
operator would normally do had to be done by hand:

1. Apply the 22 CRD manifests from the Cilium source with kubectl.
2. Patch the node's CiliumNode with a pod CIDR; the agent then waits on
   "required IPv4 PodCIDR not available".

After both, cilium-dbg reported Kubernetes: Ok 1.35, pods got agent
addresses and non-reserved identities, and two pods on one node could
ping each other. This part was not repeated on the two node lab.

## 4. Pods with no connectivity: reserved:init

This is the longest failure, and it had a wrong turn.

The k8s-snap metrics-server pod crash-looped (13 restarts at worst,
exit code 0). Its liveness probe could not reach it. `cilium-dbg
monitor -t drop` showed "Policy denied" with `host->init`, and every
pod endpoint was in identity 5, reserved:init, with enforcement on.

We first guessed the host-to-pod rule was the problem and set
`--allow-localhost=always` through `extra-args`. The setting took
effect (`cilium-dbg config -a` confirmed it) and the drops did not
change. Reading the Cilium source showed why: the host-allow rule is
only synthesised when an endpoint already has ingress rules, and a
reserved:init endpoint has none. We reverted the flag.

The real cause is that standalone mode has nothing to resolve pod
labels, so every kubelet-managed pod is default deny, including to the
host. Labelling endpoints by hand fixes it, one at a time:

    sudo cilium-snap.cilium-dbg endpoint labels <id> --add k8s:app=<name>
    sudo cilium-snap.cilium-dbg endpoint labels <id> --delete reserved:init

Ping results went from 100% loss to 0%, and metrics-server reached
Running on its next restart. Labels survive an agent restart but not pod
deletion. The smoke suite already does this for its own namespaces in
`endpoint_resolve_identity`; we reproduced it by hand with cilium-dbg.
Details: docs/findings/standalone-init-identity.md.

## 5. Second node

### 5.1 Join and shared etcd

Node 2 joined node 1's cluster with `k8s get-join-token ... --worker`
and `k8s join-cluster`. CNI install repeated by hand. For node 2 to
reach cilium's etcd, node 1's etcd was bound to 0.0.0.0:2479 (setup-etcd
warns this has no TLS or auth), and we added iptables rules so only
loopback and node 2 can reach the port. The rules are not persistent.
Node 2 has no etcd of its own, only `etcd-listen-url` pointing at
node 1.

### 5.2 The CIDR collision we wanted to see

Node 2 was first left on the default pod range 10.20.0.0/16, which
node 1 already held. The agent refused to start:

    cilium-ipam-reserve: ipv4-range=10.20.0.0/16 overlaps node 'cilium-k8s-lab' ... refusing to start

The guard works, but the visible symptom is a crash loop. There is no
allocator: we gave node 2 10.21.0.0/16 by hand. Both claims then sat
under cilium-snap/ipam/claims/ in etcd, and pods landed in their own
node's range (10.20.144.153 on node 1, 10.21.20.179 on node 2).

## 6. Cross-node traffic

### 6.1 Native routing: dropped

With `enable-auto-direct-node-routes=true`, each node installed a
route to the other's range, both agents were healthy, and Cilium logged
no drops. Pod to pod ping and TCP across nodes still failed in both
directions, while pod to internet worked.

Captures showed the frame leaving the sender with the right MACs and
nothing arriving at the receiver. Control tests from node 2:

| Source IP | Destination IP | Reached node 1 |
|---|---|---|
| made up address in the pod range | node 1's own IP | yes, reply came back |
| node 2's own IP | foreign IP routed via node 1 | no |
| made up pod range address | foreign IP routed via node 1 | no |

So spoofed sources are fine, but frames to a destination IP that is not
the peer's own are not delivered. We could not read the LXD host rules,
so the cause is not confirmed. Our guess is a stateful filter on the
host. Native routing is untested on any other network.

### 6.2 Hybrid mode: does not exist

We tried `routing-mode=hybrid`. The agent exited with "invalid routing
mode ... valid modes = {tunnel, native}". Cilium 1.20 has no such mode.

### 6.3 Tunnel mode: works

Plain `routing-mode=tunnel` also failed first, because the wrapper
always passes `--local-router-ipv4` and the agent rejects it in tunnel
mode. `snap set` cannot blank the key, since the configure hook falls
back to the default for an empty value. Overriding with an empty flag
in `extra-args` works:

    sudo snap set cilium-snap routing-mode=tunnel native-routing-cidr=10.20.0.0/15 \
                              enable-auto-direct-node-routes=false
    sudo snap set cilium-snap extra-args="--local-router-ipv4="

With VXLAN on both nodes everything passed. A capture on node 2 showed
UDP 8472 between the node IPs, with the pod traffic inside, and the
VXLAN identifiers matched the identities in the shared etcd.

## 7. Results

| Test | Result |
|---|---|
| Pod on node 1 to pod on node 2, ping | 0% loss, about 0.7 ms |
| Pod on node 2 to pod on node 1, ping | 0% loss, about 0.9 ms |
| TCP from node 1 pod to httpd in the node 2 pod | page returned |
| Node 1 host to the node 2 pod | 0% loss |
| Node 2 pod to the internet | 0% loss, masqueraded |
| Overlapping pod ranges | refused |

## 8. What was manual and what was scripted

| Step | Helper in this repo | What we did |
|---|---|---|
| Build the snap | snapcraft | ran it by hand |
| k8s bootstrap | none | config on stdin, by hand |
| CNI install, two node lab | `cilium-snap.install-cni` | not used, unsquashfs, copy and heredoc by hand |
| cilium etcd config | `cilium-snap.setup-etcd` | ran the helper, including `--force` once |
| CRD registration | none | `kubectl apply` by hand |
| Pod CIDR on CiliumNode | none | `kubectl patch` by hand |
| Endpoint labelling | `endpoint_resolve_identity` in tests/smoke/lib/snap.sh | by hand with cilium-dbg |
| Pod and traffic tests | smoke connectivity cases | by hand with kubectl and tcpdump |
| Smoke suite | tests/smoke/run.sh | not run |

## 9. Mistakes along the way

- Assumed the allow-localhost default was the cause of the crash loop
  and applied a flag that did nothing.
- Tried hybrid routing without checking that this Cilium version
  supports it.
- Left the first agent pointed at k8s-snap's TLS-only etcd and had to
  read a script to find out why it timed out.

## 10. Not settled

- The exact reason native routing frames are lost between the VMs.
- Whether the apiserver attach works on the two node lab. It was only
  run on the first machine.
- Whether 169.254.1.1 as the router address on both nodes matters under
  native routing. Under tunnel mode the question no longer applies.

## 11. Where the detail is

- docs/findings/k8s-apiserver-attach.md
- docs/findings/standalone-init-identity.md
- docs/findings/two-node-shared-etcd.md
