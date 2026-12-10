#!/bin/bash
# Shared shell functions for the cilium-snap wrappers and hooks. Sourced, not
# executed: `. "$SNAP/cilium/lib.sh"`. Logic beyond process setup lives in
# `ciliumd` (Go).

# Sets the environment shared by every wrapper and hook (idempotent).
# Example: 'cilium::common::setup_env'
cilium::common::setup_env() {
  [ -z "${_CILIUM_ENV_SETUP_ONCE:-}" ] || return 0
  _CILIUM_ENV_SETUP_ONCE=1

  set -a
  # shellcheck disable=SC1091
  . "$SNAP/cilium/defaults.env"
  # shellcheck disable=SC1091
  [ ! -f "$SNAP_DATA/config.env" ] || . "$SNAP_DATA/config.env"
  set +a

  ETCD_ENDPOINT="${ETCD_LISTEN_URL%/}"
  PATH="$SNAP/bin:$SNAP/usr/bin:$SNAP/usr/sbin:$PATH"
  export ETCD_ENDPOINT PATH
}

# Prints host:port from an http(s)://host:port URL (preserving IPv6 brackets).
# Example: 'cilium::util::url_hostport "http://127.0.0.1:2479"'
cilium::util::url_hostport() {
  local re='^https?://(\[[^]]+\]|[^:/]+):([0-9]+)/?$'
  if ! [[ "$1" =~ $re ]]; then
    echo "expected http(s)://<host>:<port>, got '$1'" >&2
    return 1
  fi
  printf '%s:%s\n' "${BASH_REMATCH[1]}" "${BASH_REMATCH[2]}"
}

# Waits for etcd at $ETCD_ENDPOINT to report healthy, for ETCD_WAIT_SECONDS.
# Example: 'cilium::util::wait_etcd'
cilium::util::wait_etcd() {
  local wait="${ETCD_WAIT_SECONDS:-60}" elapsed=0
  while true; do
    # The endpoint goes in via ETCDCTL_ENDPOINTS, not --endpoints: etcdctl 3.4
    # aborts when both are set, and callers (the smoke suite) export the former.
    if ETCDCTL_API=3 ETCDCTL_ENDPOINTS="$ETCD_ENDPOINT" timeout 5 "$SNAP/usr/bin/etcdctl" endpoint health >/dev/null 2>&1; then
      return 0
    fi
    [ "$elapsed" -lt "$wait" ] || break
    sleep 1
    elapsed=$((elapsed + 1))
  done
  echo "etcd at $ETCD_ENDPOINT not healthy after ${wait}s" >&2
  return 1
}

# Mounts bpffs and cgroup2; snapd will not do it under confinement (LP#2048506).
# Example: 'cilium::util::mounts'
cilium::util::mounts() {
  mountpoint -q "$BPF_ROOT" || mount -t bpf bpf "$BPF_ROOT"
  mkdir -p "$CGROUP_ROOT"
  mountpoint -q "$CGROUP_ROOT" || mount -t cgroup2 none "$CGROUP_ROOT"
}

# Refreshes the eBPF sources from $SNAP into the writable --lib-dir.
# Example: 'cilium::util::stage_datapath "$SNAP_COMMON/cilium/lib"'
cilium::util::stage_datapath() {
  mkdir -p "$1/bpf"
  rsync -a --delete "$SNAP/var/lib/cilium/bpf/" "$1/bpf/"
}

# Prints the interface carrying the IPv4 default route.
# Example: 'cilium::util::default_interface'
cilium::util::default_interface() {
  # Scans for the `dev` keyword: a gatewayless default route
  # (`default dev wg0 scope link`) has no fixed field position.
  ip -4 route show default | awk '{for (i = 1; i < NF; i++) if ($i == "dev") {print $(i + 1); exit}}'
}

# Records a file created outside $SNAP so the remove hook can delete it.
# Example: 'cilium::cni::record /opt/cni/bin/cilium-cni'
cilium::cni::record() {
  local manifest="$SNAP_COMMON/installed-cni"
  mkdir -p "$SNAP_COMMON"
  grep -qxF -- "$1" "$manifest" 2>/dev/null || echo "$1" >> "$manifest"
}

# Installs cilium-cni, any missing reference plugins and the conflist.
# Example: 'cilium::cni::install'
cilium::cni::install() {
  local bin_dir="${CNI_BIN_DIR:-/opt/cni/bin}" conf_dir="${CNI_CONF_DIR:-/etc/cni/net.d}"
  local bin name

  mkdir -p "$bin_dir" "$conf_dir"

  # k8s-snap ships the same reference plugins: never replace one that exists.
  for bin in "$SNAP"/opt/cni/bin/*; do
    [ -f "$bin" ] || continue
    name="$(basename "$bin")"
    if [ "$name" = cilium-cni ] || [ ! -e "$bin_dir/$name" ]; then
      install -m 0755 "$bin" "$bin_dir/$name"
      cilium::cni::record "$bin_dir/$name"
      echo "installed $name -> $bin_dir"
    else
      echo "kept existing $name in $bin_dir"
    fi
  done

  local tmp
  tmp="$(mktemp "$conf_dir/.05-cilium.conflist.XXXXXX")"
  cat > "$tmp" <<CONF
{
  "cniVersion": "1.0.0",
  "name": "cilium",
  "plugins": [
    {
      "type": "cilium-cni",
      "enable-debug": false
    },
    {
      "type": "portmap",
      "capabilities": { "portMappings": true }
    }
  ]
}
CONF
  chmod 0644 "$tmp"
  mv -f "$tmp" "$conf_dir/05-cilium.conflist"
  cilium::cni::record "$conf_dir/05-cilium.conflist"
  echo "installed CNI config  -> $conf_dir/05-cilium.conflist"
}

# Re-copies cilium-cni when it is missing or differs (k8s-snap wipes /opt/cni/bin).
# Example: 'cilium::cni::ensure_binary'
cilium::cni::ensure_binary() {
  local bin_dir="${CNI_BIN_DIR:-/opt/cni/bin}"
  if ! cmp -s "$SNAP/opt/cni/bin/cilium-cni" "$bin_dir/cilium-cni"; then
    mkdir -p "$bin_dir"
    install -m 0755 "$SNAP/opt/cni/bin/cilium-cni" "$bin_dir/cilium-cni"
    cilium::cni::record "$bin_dir/cilium-cni"
  fi
}

# Deletes exactly the CNI files install-cni recorded in $SNAP_COMMON/installed-cni.
# Example: 'cilium::remove::cni'
cilium::remove::cni() {
  local manifest="$SNAP_COMMON/installed-cni" file
  [ -f "$manifest" ] || return 0
  while IFS= read -r file; do
    [ -z "$file" ] || rm -f -- "$file"
  done < "$manifest"
  rm -f "$manifest"
}

# Checks that the etcd client and peer addresses carry numeric ports 1-65535;
# the ports land verbatim in iptables --dport and etcd.conf.yml.
# Example: 'cilium::etcd::validate_ports'
cilium::etcd::validate_ports() {
  local port
  for port in "${ETCD_BIND_ADDRESS##*:}" "${ETCD_PEER_ADDRESS##*:}"; do
    if ! [[ "$port" =~ ^[0-9]+$ ]] || [ "$port" -lt 1 ] || [ "$port" -gt 65535 ]; then
      echo "invalid etcd address '$ETCD_BIND_ADDRESS' / '$ETCD_PEER_ADDRESS': ports must be 1-65535" >&2
      return 1
    fi
  done
}

# Refuses a non-loopback etcd bind without an allow-list.
# Example: 'cilium::etcd::validate_bind'
cilium::etcd::validate_bind() {
  cilium::etcd::validate_ports || return 1
  local host="${ETCD_BIND_ADDRESS%:*}"
  case "$host" in
    127.* | localhost) return 0 ;;
    '*' | 0.0.0.0 | *:*)
      echo "refusing to bind etcd to $host: only concrete IPv4 addresses or loopback are supported" >&2
      return 1
      ;;
  esac
  if [ -z "${ETCD_ALLOWED_CIDRS//[ ,]/}" ]; then
    echo "refusing to bind etcd to $host without etcd-allowed-cidrs" >&2
    return 1
  fi
}

# Restricts the etcd client and peer ports to loopback plus ETCD_ALLOWED_CIDRS.
# Does not tear down existing rules on loopback config; setup-etcd calls
# cilium::remove::firewall only after etcd has actually rebound to loopback.
# Example: 'cilium::etcd::firewall'
cilium::etcd::_populate_firewall_chain() {
  local target="$1" cidr
  shift
  iptables -w -A "$target" -i lo -j ACCEPT
  iptables -w -A "$target" -s 127.0.0.0/8 -j ACCEPT
  for cidr in "$@"; do
    [ -z "$cidr" ] || iptables -w -A "$target" -s "$cidr" -j ACCEPT
  done
  iptables -w -A "$target" -j DROP
}

cilium::etcd::_lock_firewall() {
  local lock_dir="${SNAP_COMMON:-/run}"
  mkdir -p "$lock_dir"
  exec {CILIUM_FW_LOCK_FD}>"$lock_dir/etcd-firewall.lock"
  flock "$CILIUM_FW_LOCK_FD"
}

cilium::etcd::_unlock_firewall() {
  exec {CILIUM_FW_LOCK_FD}>&-
}

cilium::etcd::firewall() {
  local chain=CILIUM-SNAP-ETCD tmp=CILIUM-SNAP-ETCD-NEW port
  local client_port="${ETCD_BIND_ADDRESS##*:}" peer_port="${ETCD_PEER_ADDRESS##*:}"
  local -a cidrs=()

  case "${ETCD_BIND_ADDRESS%:*}" in
    127.* | localhost) return 0 ;;
  esac
  cilium::etcd::validate_ports || return 1
  cilium::etcd::validate_bind

  IFS=', ' read -r -a cidrs <<< "$ETCD_ALLOWED_CIDRS"

  cilium::etcd::_lock_firewall
  # Build validated rules in a staging chain first so a bad rule never drops
  # active protection; jump to $tmp at rule 1 while replacing $chain's body.
  iptables -w -N "$tmp" 2>/dev/null || iptables -w -F "$tmp"
  cilium::etcd::_populate_firewall_chain "$tmp" "${cidrs[@]}"

  iptables -w -N "$chain" 2>/dev/null || true
  for port in "$client_port" "$peer_port"; do
    iptables -w -C INPUT -p tcp --dport "$port" -j "$chain" 2>/dev/null ||
      iptables -w -I INPUT -p tcp --dport "$port" -j "$chain"
  done

  iptables -w -I "$chain" 1 -j "$tmp"
  while iptables -w -D "$chain" 2 2>/dev/null; do :; done
  cilium::etcd::_populate_firewall_chain "$chain" "${cidrs[@]}"
  iptables -w -D "$chain" 1
  iptables -w -F "$tmp" 2>/dev/null || true
  iptables -w -X "$tmp" 2>/dev/null || true
  cilium::etcd::_unlock_firewall
}

# Prunes INPUT jumps to CILIUM-SNAP-ETCD for ports no longer configured.
# Called by setup-etcd only after etcd has restarted on the new port.
# Example: 'cilium::etcd::prune_firewall_ports'
cilium::etcd::prune_firewall_ports() {
  local chain=CILIUM-SNAP-ETCD rule
  local client_port="${ETCD_BIND_ADDRESS##*:}" peer_port="${ETCD_PEER_ADDRESS##*:}"
  local -a args=()

  command -v iptables >/dev/null 2>&1 || return 0
  cilium::etcd::_lock_firewall
  while IFS= read -r rule; do
    case "$rule" in
      *"--dport $client_port "* | *"--dport $peer_port "*) continue ;;
    esac
    read -r -a args <<< "$rule"
    args[0]=-D
    iptables -w "${args[@]}" || true
  done < <(iptables -w -S INPUT 2>/dev/null | grep -- "-j $chain\$" || true)
  cilium::etcd::_unlock_firewall
}

# Removes the etcd firewall chain and the INPUT jumps to it.
# Example: 'cilium::remove::firewall'
cilium::remove::firewall() {
  local chain=CILIUM-SNAP-ETCD rule
  local -a args

  command -v iptables >/dev/null 2>&1 || return 0
  cilium::etcd::_lock_firewall
  while IFS= read -r rule; do
    read -r -a args <<< "$rule"
    args[0]=-D
    iptables -w "${args[@]}" || true
  done < <(iptables -w -S INPUT 2>/dev/null | grep -- "-j $chain\$" || true)
  iptables -w -F "$chain" 2>/dev/null || true
  iptables -w -X "$chain" 2>/dev/null || true
  cilium::etcd::_unlock_firewall
}

# Runs kubectl (or `k8s kubectl` when absent) against the given kubeconfig.
# Example: 'cilium::k8s::kubectl /etc/kubernetes/admin.conf get nodes'
cilium::k8s::kubectl() {
  local kubeconfig="$1"
  shift
  if command -v kubectl >/dev/null 2>&1; then
    kubectl --kubeconfig "$kubeconfig" "$@"
  else
    k8s kubectl --kubeconfig "$kubeconfig" "$@"
  fi
}
