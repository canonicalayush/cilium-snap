# Experiments Directory (docs/experiments/)

## Overview
Human-style reports of hands-on experiments run against this snap on
disposable machines. Each report tells the story in order, including
failed attempts and wrong turns. They complement the sourced findings in
../findings/, which hold the evidence and line references.

## Key Files
- pod-to-pod-network.md: k8s-snap with the network feature off, cilium-snap
  attached by hand, two nodes on one etcd, and cross-node pod traffic in
  native and tunnel modes. The steps were done manually, not through the
  repo's helper scripts or smoke suite.

## Conventions
- State what was done manually versus with a shipped script or test.
- Record failures and mistakes, not only the working path.
- Report only what was observed. Mark guesses as guesses.
- Link to the matching findings document for the evidence.
- No em dashes.
