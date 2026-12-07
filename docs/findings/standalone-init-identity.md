# Pods stay in reserved:init under the standalone agent

> Agent-generated research summary, produced by an AI coding assistant
> while debugging a crash-looping pod on a test VM and reading the
> upstream source. Treat it as a well-evidenced starting point, not an
> authoritative spec. Claims marked INFERENCE were not directly observed.
> Check the cited file and line references before relying on a claim
> here.

Observed with cilium-snap 1.20.0 (Cilium commit 450c53145d) under
kubelet-driven pods on k8s-snap v1.35.10. Cilium line references are
against that commit.

Short answer: with `--enable-k8s=false` nothing resolves a pod's
labels, so every endpoint keeps the reserved:init identity, and that
identity is default deny in both directions. Pods get an IP but have no
connectivity, not even to the host.

## 1. The symptom that exposed it

The k8s-snap metrics-server pod was in CrashLoopBackOff (13 restarts at
worst) with exit code 0. Its liveness probe is an HTTPS GET
from the kubelet, 1 second timeout, 10 second period, 3 failures. The
kubelet killed it after 30 seconds each cycle, which matches the
Started and Finished times in `kubectl describe`.

The pod had an IP from the agent and its endpoint was ready. The probe
could not reach it.

## 2. Evidence

`cilium-dbg monitor -t drop` while pinging a pod from the host:

    xx drop (Policy denied) ... to endpoint 267 ... identity host->init: 169.254.1.1 -> 10.20.3.166 icmp EchoRequest

The ping itself printed "sendmsg: No buffer space available", which is
the error a BPF drop on the host send path gives.

From inside a pod, every direction was denied:

| From | To | Result | Drop reason |
|---|---|---|---|
| host | pod | 100% loss | host->init |
| pod | host IP | 100% loss | init->host |
| pod | internet | 100% loss | |
| pod | other pod | 100% loss | |
| metrics-server | apiserver service IP :443 | SYN dropped | init->world |

`cilium-dbg endpoint list` showed identity 5, label reserved:init and
policy enforcement Enabled for ingress and egress on every pod
endpoint, with an empty BPF policy map (`cilium-dbg bpf policy get`).

## 3. Why

pkg/policy/repository.go:475-481:

    // If the endpoint has the reserved:init label, i.e. if it has not yet
    // received any labels, always enforce policy (default deny).
    if policyMode == option.AlwaysEnforce || lbls.Has(labels.IDNameInit) {

An endpoint starts in reserved:init and leaves it when something
supplies labels. In Kubernetes mode that is the pod watcher. With the
standalone flags there is no such source.

The smoke suite already knows this. tests/smoke/cases/70-connectivity.sh:42
says "Without an orchestrator the endpoint stays in reserved:init, where
the datapath default-denies traffic until an identity is resolved", and
its helper endpoint_resolve_identity (tests/smoke/lib/snap.sh:84) labels
each endpoint by hand.

## 4. A fix that did not work: allow-localhost

The first hypothesis was `--allow-localhost=always`. The default
`auto` only allows the host to reach local pods when running under
Kubernetes (daemon/cmd/daemon.go:93-95, which logs "k8s mode: Allowing
localhost to reach local endpoints"). Setting it through `extra-args`
did take effect (`cilium-dbg config -a` showed AllowLocalhost: always)
and the drops continued unchanged.

Reason: the host-allow rule is synthesised only inside
`if len(rulesIngress) > 0` (pkg/policy/repository.go:492-493). A
reserved:init endpoint with no policy rules has no ingress rules, so no
host-allow rule is added, and the default deny from section 3 stands.

The flag was reverted. It is not a fix for this problem.

## 5. The working fix, manual labelling

Per endpoint, using the endpoint id from `cilium-dbg endpoint list`:

    sudo cilium-snap.cilium-dbg endpoint labels <id> --add k8s:app=<name>
    sudo cilium-snap.cilium-dbg endpoint labels <id> --delete reserved:init

Observed result:

| Check | Before | After |
|---|---|---|
| Endpoint identity | 5 (reserved:init) | allocated from etcd, for example 7524 |
| Policy enforcement | Enabled / Enabled | Disabled / Disabled |
| Host to pod ping | 100% loss | 0% loss |
| Pod to host ping | 100% loss | 0% loss |
| Pod to pod ping (both labelled) | 100% loss | 0% loss |

With one endpoint labelled and the other not, traffic to the unlabelled
one is still dropped, so the identity is per endpoint.

After labelling the metrics-server endpoint, the pod reached 1/1
Running on its next restart cycle.

The labels survived an agent restart: endpoints were restored with
their labels. They do not survive pod deletion, since a new pod gets a
new endpoint in reserved:init.

## 6. Consequences

- In standalone mode, kubelet-managed pods cannot work without manual
  per-pod labelling. Plain network namespaces driven by the smoke suite
  work because the suite labels them.
- Anything the host must reach, including probes, is affected.
- The apiserver attach in k8s-apiserver-attach.md is what removes this,
  because the agent then reads pod labels itself.
- INFERENCE: a hook, such as a CNI wrapper or a small watcher that
  derives a label from the pod name and namespace in the CNI arguments,
  would make standalone mode usable under a kubelet. Not tested.
