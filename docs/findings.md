# Findings

Index of investigation write-ups kept in findings/, one file per finding.

These are agent-summarised findings: an AI coding assistant wrote them
after reading this repo and upstream Cilium source. Treat them as a
useful starting point, not a substitute for review. Verify a claim
against the cited source before relying on it, especially anything
flagged as a gap or recommendation.

The existing findings describe the repository before the ciliumd refactor
(bash IPAM reservation script, etcd on 2379, `snap/local/`); the
architecture, configuration and setup docs are current.

Add a new finding under findings/ and list it below. Do not inline
findings into this file.

## Index

- [How cilium-snap replaces Cilium's Kubernetes CRDs](findings/crd-replacement.md).
  Which of upstream Cilium's 25 CRDs this snap's standalone packaging
  replaces, which it avoids needing, and which gaps remain. Notably: no
  network policy or load-balancer state delivery mechanism is wired up
  yet.
- [What etcd actually does for cilium-agent in this snap](findings/etcd-role.md).
  Key-by-key breakdown of what kvstore mode actually carries (identities,
  node records, pod IP-to-identity mappings) versus what it does not
  (policy, local endpoint state, service/load-balancer state), with the
  failure modes when etcd is absent or late.
- [Attaching cilium-snap to a k8s-snap kube-apiserver](findings/k8s-apiserver-attach.md).
  Bootstrapping k8s-snap with the network feature off, installing the
  CNI by hand, the etcd port and TLS conflict with k8s-snap's own etcd,
  and what the agent needs after an `extra-args` override: the Cilium
  CRDs and a per-node pod CIDR, neither of which the snap supplies.
- [Pods stay in reserved:init under the standalone agent](findings/standalone-init-identity.md).
  Why every kubelet-managed pod gets an IP but no connectivity (default
  deny for the init identity), why allow-localhost does not help, and
  the manual labelling that fixes it per endpoint.
- [Two cilium-snap nodes sharing one etcd](findings/two-node-shared-etcd.md).
  How the IPAM claim guard behaves, the etcd claim and node records,
  native routing dropped between the lab VMs, and the VXLAN tunnel
  setup that worked, including the two wrapper limits it exposed.
