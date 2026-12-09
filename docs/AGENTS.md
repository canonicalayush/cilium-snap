# Docs Directory (docs/)

## Overview
Project documentation: architecture, setup, configuration and testing
guides, an architecture diagram, a standalone Cilium architecture primer,
and the findings index with its per-investigation write-ups in findings/.

## Key Files & Directories
- architecture.md: build-time and runtime architecture, snap parts,
  apps, lifecycle hooks, the agent startup sequence and the replaced operator duties.
- cilium-snap-architecture.svg: diagram embedded in architecture.md.
- cilium-snap-architecture.excalidraw: editable source for the diagram,
  open at excalidraw.com.
- setup.md: build and install walkthrough.
- configuration.md: full `snap set` key reference and the multi-agent
  setup recipe.
- testing.md: smoke suite usage, structure, ciliumd unit tests, the two-node e2e, and CI workflows.
- cilium-primer.md: standalone reference on upstream Cilium itself (not
  this packaging): components, eBPF datapath, identity, CRDs, routing,
  IPAM, kube-proxy replacement, policy, Hubble, the cilium/cilium-dbg/hubble
  CLIs, and a debugging checklist. Grounded in docs.cilium.io, no
  dependency on anything else in this repo.
- findings.md: index of agent-summarised investigation write-ups kept
  in findings/. Add new findings there and list them here, don't inline
  them.
- findings/: individual findings documents referenced from findings.md.
- experiments/: human-style reports of hands-on experiments, including
  failed attempts, with links to the matching findings.
