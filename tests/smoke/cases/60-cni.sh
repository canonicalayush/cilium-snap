#!/bin/bash
# CNI: the one-shot host installer and the plugin it drops.

test_install_cni_places_binaries() {
  local out
  out="$("$INSTALL_CNI" 2>&1)" || fail "install-cni failed: $out"

  assert_matches "$out" "installed cilium-cni ->" "install-cni reports cilium-cni"
  local bin
  for bin in loopback portmap host-local; do
    assert_matches "$out" "(installed|kept existing) ${bin} " "install-cni reports ${bin}"
  done

  local bin_dir
  bin_dir="$(printf '%s' "$out" | sed -n 's/.*installed cilium-cni *-> *//p' | tail -1)"
  assert_ne "" "$bin_dir" "install-cni reports a target binary directory"
  info "CNI binary directory: $bin_dir"

  for bin in cilium-cni loopback portmap host-local; do
    assert_executable "${bin_dir}/${bin}" "${bin} installed on the host"
  done
}

test_install_cni_writes_valid_conflist() {
  local conf
  conf="$(cni_conf_path)" || fail "install-cni failed while resolving the conflist path"
  assert_ne "" "$conf" "install-cni reports a conflist path"
  assert_file "$conf" "CNI conflist written"
  assert_json "$conf" "CNI conflist is valid JSON"

  local name version plugins
  name="$(jq -r '.name' "$conf")"
  version="$(jq -r '.cniVersion' "$conf")"
  plugins="$(jq -r '[.plugins[].type] | join(",")' "$conf")"

  assert_eq "cilium" "$name" "conflist declares the cilium network"
  assert_matches "$version" "^1\.[0-9]+\.[0-9]+$" "conflist declares a CNI 1.x version"
  assert_contains "$plugins" "cilium-cni" "conflist chains the cilium-cni plugin"
  assert_contains "$plugins" "portmap" "conflist chains portmap for host port mappings"

  local portmap_caps
  portmap_caps="$(jq -r '.plugins[] | select(.type=="portmap") | .capabilities.portMappings' "$conf")"
  assert_eq "true" "$portmap_caps" "portmap advertises the portMappings capability"
}

test_install_cni_is_idempotent() {
  # It is a one-shot command users are told to re-run after a refresh.
  local first second
  first="$(cni_conf_path)"
  "$INSTALL_CNI" >/dev/null 2>&1 || fail "second install-cni run failed"
  second="$(cni_conf_path)"
  assert_eq "$first" "$second" "repeated install-cni runs target the same conflist"
  assert_json "$second" "conflist still valid after reinstalling"
}

test_cni_plugin_reports_version() {
  # CNI_COMMAND=VERSION is the spec handshake every runtime performs first.
  local bin_dir out
  bin_dir="${CNI_BIN_DIR:-/opt/cni/bin}"
  out="$(CNI_COMMAND=VERSION CNI_PATH="$bin_dir" "${bin_dir}/cilium-cni" </dev/null 2>&1)" \
    || fail "cilium-cni VERSION handshake failed: $out"

  printf '%s' "$out" | jq empty 2>/dev/null || fail "VERSION output is not JSON: $out"
  local supported
  supported="$(printf '%s' "$out" | jq -r '.supportedVersions | join(",")')"
  assert_contains "$supported" "1.0.0" "cilium-cni supports CNI 1.0.0"
}

test_cni_plugin_rejects_bad_invocation() {
  # A plugin that returns success on garbage input would mask real failures in
  # the ADD path below. libcni reads stdin to EOF before dispatching on
  # CNI_COMMAND, so an unredirected stdin can hang forever instead of
  # exercising the unknown-command path; feed it a valid netconf.
  local bin_dir
  bin_dir="${CNI_BIN_DIR:-/opt/cni/bin}"
  assert_cmd_fails "cilium-cni rejects an unknown CNI_COMMAND" \
    env CNI_COMMAND=NONSENSE CNI_PATH="$bin_dir" "${bin_dir}/cilium-cni" \
    <<<'{"cniVersion":"1.0.0","name":"cilium","type":"cilium-cni"}'
}

test_install_cni_is_non_destructive() {
  # k8s-snap ships its own loopback/portmap/host-local. install-cni must keep
  # existing ones, and the remove path must delete only what was recorded.
  # Runs the lib functions against a sandbox so the host CNI directory and the
  # snap's own manifest stay untouched.
  SMOKE_CNI_ROOT="$(mktemp -d)"
  trap 'rm -rf "$SMOKE_CNI_ROOT"' EXIT
  mkdir -p "$SMOKE_CNI_ROOT/bin" "$SMOKE_CNI_ROOT/conf" "$SMOKE_CNI_ROOT/common"
  printf 'k8s-snap' > "$SMOKE_CNI_ROOT/bin/host-local"
  printf 'k8s-snap' > "$SMOKE_CNI_ROOT/bin/unrelated"

  local snap="/snap/${SNAP_NAME}/current"
  SNAP="$snap" SNAP_COMMON="$SMOKE_CNI_ROOT/common" SNAP_DATA="$SMOKE_CNI_ROOT/common" \
    CNI_BIN_DIR="$SMOKE_CNI_ROOT/bin" CNI_CONF_DIR="$SMOKE_CNI_ROOT/conf" \
    bash -c '. "$SNAP/cilium/lib.sh"; cilium::cni::install' >/dev/null \
    || fail "sandboxed install-cni failed"

  assert_eq "k8s-snap" "$(cat "$SMOKE_CNI_ROOT/bin/host-local")" "a pre-existing host-local is not overwritten"
  assert_executable "$SMOKE_CNI_ROOT/bin/cilium-cni" "cilium-cni installed"
  assert_executable "$SMOKE_CNI_ROOT/bin/loopback" "a missing loopback is installed"
  assert_not_contains "$(cat "$SMOKE_CNI_ROOT/common/installed-cni")" "host-local" \
    "the pre-existing host-local is not recorded for removal"

  SNAP="$snap" SNAP_COMMON="$SMOKE_CNI_ROOT/common" SNAP_DATA="$SMOKE_CNI_ROOT/common" \
    CNI_BIN_DIR="$SMOKE_CNI_ROOT/bin" CNI_CONF_DIR="$SMOKE_CNI_ROOT/conf" \
    bash -c '. "$SNAP/cilium/lib.sh"; cilium::remove::cni' \
    || fail "sandboxed CNI removal failed"

  assert_file "$SMOKE_CNI_ROOT/bin/host-local" "removal keeps the pre-existing host-local"
  assert_file "$SMOKE_CNI_ROOT/bin/unrelated" "removal keeps unrelated plugins"
  [ ! -e "$SMOKE_CNI_ROOT/bin/cilium-cni" ] || fail "removal left cilium-cni behind"
  [ ! -e "$SMOKE_CNI_ROOT/bin/loopback" ] || fail "removal left the loopback it installed"
  [ ! -e "$SMOKE_CNI_ROOT/conf/05-cilium.conflist" ] || fail "removal left the conflist behind"
  log "ok: removal deleted exactly what install recorded"
}
