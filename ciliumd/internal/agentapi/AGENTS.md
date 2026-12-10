# Agent API (`internal/agentapi/`)

## Overview
Minimal hand-rolled client for the cilium-agent REST API on `/var/run/cilium/cilium.sock`.

## Responsibilities
- List and get endpoints (IPv4, security-relevant labels) and patch an endpoint's user labels.
- `Client` is an interface so consumers test against fakes.

## Key Files & Directories
- `agentapi.go`, `agentapi_test.go`.
