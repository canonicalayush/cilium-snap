#!/bin/bash
# Agent: the standalone configuration the snap exists to produce.

test_agent_status_ok() {
  local state
  state="$(cilium_status_field '.cilium.state')"
  assert_eq "Ok" "$state" "agent reports overall state Ok"
}

test_running_without_kubernetes() {
  # The entire point of this snap. If this ever reports anything but Disabled,
  # the agent has found an apiserver and the standalone path is untested.
  local state
  state="$(cilium_status_field '.kubernetes.state')"
  assert_eq "Disabled" "$state" "Kubernetes integration is disabled"
}

test_ipam_cluster_pool_active() {
  local ipam_status node_range
  ipam_status="$(cilium_status_field '.ipam.status')"
  node_range="$(node_cidr)"

  assert_contains "$ipam_status" "$node_range" \
    "IPAM allocates from the node's claimed block ($node_range)"
  assert_matches "$ipam_status" "IPv4: [0-9]+/[0-9]+ allocated" \
    "IPAM reports IPv4 allocation counters"
}

# --- ciliumd ipam ---------------------------------------------------------
# cluster-pool's per-node CIDR has no operator to allocate it; ciliumd carves
# it from the pool in etcd. These confirm the running agent holds its own
# claim, that overlapping claims are refused, and that carving is stable.

test_ipam_range_claimed_in_etcd() {
  local node_name claimed
  node_name="$("$CILIUMCTL" node-name)"

  claimed="$("$ETCDCTL" get "cilium-snap/ipam/claims/${node_name}" --print-value-only 2>&1)" \
    || fail "failed to read this node's IPAM claim from etcd: $claimed"
  assert_eq "$(node_cidr)" "$claimed" \
    "this node's claim is stored in etcd under its own name"
  ip_in_cidr "${claimed%%/*}" "$(cluster_pod_cidr)" \
    || fail "claim $claimed is outside the pod pool $(cluster_pod_cidr)"
  log "ok: claim lies inside the pod pool"
}

test_ipam_collision_rejected() {
  # A second node claiming a range that overlaps the running agent's must be
  # refused, not silently accepted. set -eu is active per-case, so the
  # expected non-zero exit has to be caught by a conditional, not $?.
  # other_node deliberately not `local`: the EXIT trap expands it after this
  # function returns.
  local overlapping out
  overlapping="$(node_cidr)"
  other_node="cilium-smoke-other-node-$$"
  trap '"$CILIUMCTL" ipam release --node "$other_node" >/dev/null 2>&1 || true' EXIT

  if out="$("$CILIUMCTL" ipam claim --node "$other_node" --range "$overlapping" 2>&1)"; then
    fail "ciliumctl accepted an overlapping claim for a second node"
  fi
  assert_contains "$out" "overlaps node" "rejection names the colliding node"

  local leaked
  leaked="$("$ETCDCTL" get "cilium-snap/ipam/claims/${other_node}" --print-value-only 2>/dev/null)"
  assert_eq "" "$leaked" "the rejected claim was not written to etcd"
}

test_ipam_local_interface_rejected() {
  # The host's own subnet can never be a pod block.
  other_node="cilium-smoke-other-node-local-$$"
  trap '"$CILIUMCTL" ipam release --node "$other_node" >/dev/null 2>&1 || true' EXIT

  local iface prefix out
  iface="$(ip -4 route show default | awk '{for (i = 1; i < NF; i++) if ($i == "dev") {print $(i + 1); exit}}')"
  [ -n "$iface" ] || skip "no default-route interface"
  prefix="$(ip -4 -o addr show dev "$iface" | awk '{print $4; exit}')"
  [ -n "$prefix" ] || skip "default-route interface $iface has no IPv4 address"

  if out="$("$CILIUMCTL" ipam claim --node "$other_node" --range "$prefix" 2>&1)"; then
    fail "ciliumctl accepted a claim overlapping the host interface $prefix"
  fi
  assert_contains "$out" "overlaps" "rejection reports the overlap with $prefix"
}

test_ipam_disjoint_claim_accepted() {
  # A genuinely free in-pool range must still be claimable -- the check rejects
  # collisions, not every second claimant.
  other_node="cilium-smoke-other-node-disjoint-$$"
  trap '"$CILIUMCTL" ipam release --node "$other_node" >/dev/null 2>&1 || true' EXIT

  local pool range out
  pool="$(cluster_pod_cidr)"
  range="${pool%.*.*}.250.0/24"
  if out="$("$CILIUMCTL" ipam claim --node "$other_node" --range "$range" 2>&1)"; then
    :
  else
    case "$out" in
      *"overlaps"*) skip "disjoint-claim range $range overlaps an existing reservation" ;;
      *) fail "ciliumctl rejected a disjoint range: $out" ;;
    esac
  fi

  local claimed
  claimed="$("$ETCDCTL" get "cilium-snap/ipam/claims/${other_node}" --print-value-only)"
  assert_eq "$range" "$claimed" "the disjoint claim was written to etcd"
}

test_ipam_carves_distinct_blocks() {
  trap 'for n in smoke-n1 smoke-n2 smoke-n3 smoke-n4; do "$CILIUMCTL" ipam release --node "$n" >/dev/null 2>&1 || true; done' EXIT

  local pool a b c again n
  pool="$(cluster_pod_cidr)"
  a="$("$CILIUMCTL" ipam claim --node smoke-n1 --range "")"
  b="$("$CILIUMCTL" ipam claim --node smoke-n2 --range "")"
  c="$("$CILIUMCTL" ipam claim --node smoke-n3 --range "")"
  info "carved $a $b $c from $pool"

  assert_ne "$a" "$b" "first two carved blocks differ"
  assert_ne "$a" "$c" "first and third carved blocks differ"
  assert_ne "$b" "$c" "second and third carved blocks differ"
  for n in "$a" "$b" "$c"; do
    ip_in_cidr "${n%%/*}" "$pool" || fail "carved block $n is outside the pool $pool"
  done
  log "ok: every carved block lies inside the pool"

  again="$("$CILIUMCTL" ipam claim --node smoke-n2 --range "")"
  assert_eq "$b" "$again" "repeating a claim returns the identical block"

  "$CILIUMCTL" ipam release --node smoke-n2 >/dev/null
  again="$("$CILIUMCTL" ipam claim --node smoke-n4 --range "")"
  assert_eq "$b" "$again" "a released block is reused by the next claim"
}

test_identity_allocation_via_kvstore() {
  # --identity-allocation-mode=kvstore is what replaces CiliumIdentity CRDs.
  local range_min range_max
  range_min="$(cilium_status_field '.["identity-range"]["min-identity"]')"
  range_max="$(cilium_status_field '.["identity-range"]["max-identity"]')"
  assert_ne "null" "$range_min" "agent exposes a global identity range minimum"
  [ "$range_max" -gt "$range_min" ] || fail "identity range is empty: $range_min..$range_max"
  log "ok: global identity range $range_min..$range_max"
}

test_controllers_healthy() {
  local json total failing
  json="$("$CILIUM_DBG" status --all-controllers -o json 2>/dev/null)"
  total="$(printf '%s' "$json" | jq -r '.controllers | length')"
  [ "$total" -gt 0 ] || fail "agent reports no controllers at all"

  failing="$(printf '%s' "$json" \
    | jq -r '[.controllers[] | select((.status["consecutive-failure-count"] // 0) > 0) | .name] | join(", ")')"
  assert_eq "" "$failing" "no controller is in consecutive failure ($total controllers running)"
}

test_host_endpoint_present() {
  # The agent always manages a reserved:host endpoint for the node itself.
  local host_ep
  host_ep="$("$CILIUM_DBG" endpoint list -o json \
    | jq -r '[.[] | select(.status.labels["security-relevant"][]? == "reserved:host")] | length')"
  assert_eq "1" "$host_ep" "the reserved:host endpoint exists"
}

test_routing_and_masquerade_configuration() {
  local routing masq_enabled snat_exclusion
  routing="$(cilium_status_field '.routing["inter-host-routing-mode"]')"
  # Status spells the mode with a leading capital; the config key is lowercase.
  assert_eq "$(snap_config ROUTING_MODE)" "$(printf '%s' "$routing" | tr '[:upper:]' '[:lower:]')" \
    "agent uses the configured routing mode"

  masq_enabled="$(cilium_status_field '.masquerading.enabled')"
  assert_eq "true" "$masq_enabled" "IPv4 masquerading is enabled for pod egress"

  # Native routing plus masquerade requires an explicit native routing CIDR;
  # the agent turns that into the SNAT exclusion range.
  snat_exclusion="$(cilium_status_field '.masquerading["snat-exclusion-cidr-v4"]')"
  local native
  native="$(snap_config NATIVE_ROUTING_CIDR)"
  [ -n "$native" ] || native="$(cluster_pod_cidr)"
  assert_eq "$native" "$snat_exclusion" \
    "pod-to-pod traffic is excluded from SNAT"
}

test_proxy_binds_router_ip() {
  local proxy_ip
  proxy_ip="$(cilium_status_field '.proxy.ip')"
  if [ "$(snap_config ROUTING_MODE)" = native ]; then
    assert_eq "$(snap_config LOCAL_ROUTER_IPV4)" "$proxy_ip" \
      "proxy binds the configured router IP"
  else
    ip_in_cidr "$proxy_ip" "$(node_cidr)" || fail "proxy IP $proxy_ip is outside node CIDR $(node_cidr)"
  fi
}

test_cni_config_management_disabled() {
  # There is no kubelet here, so the agent must not try to own the CNI
  # conflist; install-cni writes it instead.
  local state
  state="$(cilium_status_field '.["cni-file"].state')"
  assert_eq "Disabled" "$state" "agent does not manage the CNI configuration file"

  local chaining
  chaining="$(cilium_status_field '.["cni-chaining"].mode')"
  assert_eq "none" "$chaining" "CNI chaining is not in use"
}
