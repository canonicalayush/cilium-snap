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

# Reports whether $1 is a valid 4-octet IPv4 address (no leading zeros).
# Example: 'cilium::util::is_ipv4 "10.0.0.1"'
cilium::util::is_ipv4() {
  local octet
  local -a octets=()
  [[ "$1" =~ ^(0|[1-9][0-9]{0,2})(\.(0|[1-9][0-9]{0,2})){3}$ ]] || return 1
  IFS=. read -r -a octets <<< "$1"
  for octet in "${octets[@]}"; do
    [ "$octet" -le 255 ] || return 1
  done
}

# Reports whether $1 is a valid IPv4 CIDR (no leading zeros).
# Example: 'cilium::util::is_ipv4_cidr "10.0.0.0/24"'
cilium::util::is_ipv4_cidr() {
  local ip="${1%/*}" prefix="${1#*/}"
  [[ "$1" == */* ]] || return 1
  [[ "$prefix" =~ ^(0|[1-9][0-9]?)$ ]] || return 1
  [ "$prefix" -le 32 ] || return 1
  cilium::util::is_ipv4 "$ip"
}

# Reports whether $1 is localhost or a concrete IPv4 loopback address (127.0.0.0/8).
# Example: 'cilium::util::is_loopback_host "127.0.0.1"'
cilium::util::is_loopback_host() {
  [ "$1" = localhost ] || { cilium::util::is_ipv4 "$1" && [[ "$1" == 127.* ]]; }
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
  mkdir -p "$BPF_ROOT" "$CGROUP_ROOT"
  mountpoint -q "$BPF_ROOT" || mount -t bpf bpf "$BPF_ROOT"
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

# Tracks a file created outside $SNAP so the remove hook can delete it.
# Example: 'cilium::cni::track_file /opt/cni/bin/cilium-cni'
cilium::cni::track_file() {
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
      cilium::cni::track_file "$bin_dir/$name"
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
  cilium::cni::track_file "$conf_dir/05-cilium.conflist"
  echo "installed CNI config  -> $conf_dir/05-cilium.conflist"
}

# Re-copies cilium-cni when missing or different and restores any missing
# bundled reference plugins (k8s-snap removal wipes /opt/cni/bin).
# Example: 'cilium::cni::ensure_binary'
cilium::cni::ensure_binary() {
  local bin_dir="${CNI_BIN_DIR:-/opt/cni/bin}" bin name
  mkdir -p "$bin_dir"
  for bin in "$SNAP"/opt/cni/bin/*; do
    [ -f "$bin" ] || continue
    name="$(basename "$bin")"
    if [ "$name" = cilium-cni ]; then
      if ! cmp -s "$bin" "$bin_dir/$name"; then
        install -m 0755 "$bin" "$bin_dir/$name"
        cilium::cni::track_file "$bin_dir/$name"
      fi
    elif [ ! -e "$bin_dir/$name" ]; then
      install -m 0755 "$bin" "$bin_dir/$name"
      cilium::cni::track_file "$bin_dir/$name"
    fi
  done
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
  if cilium::util::is_loopback_host "$host"; then
    return 0
  fi
  if ! cilium::util::is_ipv4 "$host" || [ "$host" = "0.0.0.0" ]; then
    echo "refusing to bind etcd to $host: only concrete IPv4 addresses or loopback are supported" >&2
    return 1
  fi
  if [[ "$ETCD_ALLOWED_CIDRS" == *$'\n'* ]]; then
    echo "invalid etcd-allowed-cidrs: newlines are not allowed" >&2
    return 1
  fi
  local cidr count=0
  local -a cidrs=()
  IFS=', ' read -r -a cidrs <<< "$ETCD_ALLOWED_CIDRS"
  for cidr in "${cidrs[@]}"; do
    [ -n "$cidr" ] || continue
    if ! cilium::util::is_ipv4_cidr "$cidr"; then
      echo "invalid etcd-allowed-cidrs entry '$cidr'" >&2
      return 1
    fi
    count=$((count + 1))
  done
  if [ "$count" -eq 0 ]; then
    echo "refusing to bind etcd to $host without etcd-allowed-cidrs" >&2
    return 1
  fi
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

# Restricts the etcd client and peer ports to loopback plus ETCD_ALLOWED_CIDRS.
# Does not tear down existing rules on loopback config; setup-etcd calls
# cilium::remove::firewall only after etcd has actually rebound to loopback.
# Example: 'cilium::etcd::firewall'
cilium::etcd::firewall() {
  local chain=CILIUM-SNAP-ETCD port cidr
  local client_port="${ETCD_BIND_ADDRESS##*:}" peer_port="${ETCD_PEER_ADDRESS##*:}"
  local -a cidrs=()

  if cilium::util::is_loopback_host "${ETCD_BIND_ADDRESS%:*}"; then
    return 0
  fi
  cilium::etcd::validate_bind || return 1

  IFS=', ' read -r -a cidrs <<< "$ETCD_ALLOWED_CIDRS"

  cilium::etcd::_lock_firewall
  # Atomic kernel replacement via iptables-restore eliminates any fail-open
  # window across concurrent updates or mid-run crashes.
  {
    echo "*filter"
    echo ":$chain - [0:0]"
    echo "-F $chain"
    echo "-A $chain -i lo -j ACCEPT"
    for cidr in "${cidrs[@]}"; do
      [ -z "$cidr" ] || printf -- '-A %s -s %s -j ACCEPT\n' "$chain" "$cidr"
    done
    echo "-A $chain -j DROP"
    echo "COMMIT"
  } | iptables-restore --noflush -w || {
    cilium::etcd::_unlock_firewall
    return 1
  }

  for port in "$client_port" "$peer_port"; do
    iptables -w -C INPUT -p tcp --dport "$port" -j "$chain" 2>/dev/null ||
      iptables -w -I INPUT -p tcp --dport "$port" -j "$chain"
  done

  if command -v ip6tables-restore >/dev/null 2>&1 && ip6tables -w -L INPUT -n >/dev/null 2>&1; then
    {
      echo "*filter"
      echo ":$chain - [0:0]"
      echo "-F $chain"
      echo "-A $chain -i lo -j ACCEPT"
      echo "-A $chain -j DROP"
      echo "COMMIT"
    } | ip6tables-restore --noflush -w || {
      cilium::etcd::_unlock_firewall
      return 1
    }
    for port in "$client_port" "$peer_port"; do
      ip6tables -w -C INPUT -p tcp --dport "$port" -j "$chain" 2>/dev/null ||
        ip6tables -w -I INPUT -p tcp --dport "$port" -j "$chain"
    done
  fi
  cilium::etcd::_unlock_firewall
}

# Installs and enables a self-contained boot-time systemd oneshot that restores
# CILIUM-SNAP-ETCD before snap.etcd.etcd.service starts on reboot (no $SNAP
# dependency, so it works before snap mounts and survives snap removal if etcd
# stays enabled).
# Example: 'cilium::etcd::install_firewall_unit'
cilium::etcd::install_firewall_unit() {
  local unit="/etc/systemd/system/cilium-snap-etcd-firewall.service" tmp cidr
  local client_port="${ETCD_BIND_ADDRESS##*:}" peer_port="${ETCD_PEER_ADDRESS##*:}"
  local accept_rules=""
  local -a cidrs=()

  if cilium::util::is_loopback_host "${ETCD_BIND_ADDRESS%:*}"; then
    return 0
  fi
  cilium::etcd::validate_bind || return 1
  command -v systemctl >/dev/null 2>&1 || return 0

  IFS=', ' read -r -a cidrs <<< "$ETCD_ALLOWED_CIDRS"
  for cidr in "${cidrs[@]}"; do
    [ -z "$cidr" ] || accept_rules+=" \"-A CILIUM-SNAP-ETCD -s $cidr -j ACCEPT\""
  done

  tmp="$(mktemp /etc/systemd/system/.cilium-snap-etcd-firewall.XXXXXX)"
  cat > "$tmp" <<UNIT
[Unit]
Description=Apply cilium-snap etcd firewall before etcd starts
DefaultDependencies=no
After=local-fs.target
Before=snap.etcd.etcd.service network-pre.target
Wants=network-pre.target

[Service]
Type=oneshot
RemainAfterExit=yes
ExecStart=/bin/bash -eu -c 'printf "%%s\\n" "*filter" ":CILIUM-SNAP-ETCD - [0:0]" "-F CILIUM-SNAP-ETCD" "-A CILIUM-SNAP-ETCD -i lo -j ACCEPT"${accept_rules} "-A CILIUM-SNAP-ETCD -j DROP" "COMMIT" | iptables-restore --noflush -w; for p in ${client_port} ${peer_port}; do iptables -w -C INPUT -p tcp --dport "\$p" -j CILIUM-SNAP-ETCD 2>/dev/null || iptables -w -I INPUT -p tcp --dport "\$p" -j CILIUM-SNAP-ETCD; done; if command -v ip6tables-restore >/dev/null 2>&1 && ip6tables -w -L INPUT -n >/dev/null 2>&1; then printf "%%s\\n" "*filter" ":CILIUM-SNAP-ETCD - [0:0]" "-F CILIUM-SNAP-ETCD" "-A CILIUM-SNAP-ETCD -i lo -j ACCEPT" "-A CILIUM-SNAP-ETCD -j DROP" "COMMIT" | ip6tables-restore --noflush -w; for p in ${client_port} ${peer_port}; do ip6tables -w -C INPUT -p tcp --dport "\$p" -j CILIUM-SNAP-ETCD 2>/dev/null || ip6tables -w -I INPUT -p tcp --dport "\$p" -j CILIUM-SNAP-ETCD; done; fi'

[Install]
WantedBy=multi-user.target
UNIT
  chmod 0644 "$tmp"
  mv -f "$tmp" "$unit"
  systemctl daemon-reload
  systemctl enable cilium-snap-etcd-firewall.service
}

# Disables and removes the boot-time etcd firewall systemd unit.
# Example: 'cilium::remove::firewall_unit'
cilium::remove::firewall_unit() {
  local unit="/etc/systemd/system/cilium-snap-etcd-firewall.service"
  [ -e "$unit" ] || return 0
  if command -v systemctl >/dev/null 2>&1; then
    systemctl disable cilium-snap-etcd-firewall.service 2>/dev/null || true
  fi
  rm -f "$unit"
  if command -v systemctl >/dev/null 2>&1; then
    systemctl daemon-reload 2>/dev/null || true
  fi
}

# Prunes INPUT jumps to CILIUM-SNAP-ETCD for ports no longer configured.
# Called by setup-etcd only after etcd has restarted on the new port.
# Example: 'cilium::etcd::prune_firewall_ports'
cilium::etcd::prune_firewall_ports() {
  local chain=CILIUM-SNAP-ETCD cmd rule
  local client_port="${ETCD_BIND_ADDRESS##*:}" peer_port="${ETCD_PEER_ADDRESS##*:}"
  local -a args=()

  cilium::etcd::_lock_firewall
  for cmd in iptables ip6tables; do
    command -v "$cmd" >/dev/null 2>&1 || continue
    while IFS= read -r rule; do
      case "$rule" in
        *"--dport $client_port "* | *"--dport $peer_port "*) continue ;;
      esac
      read -r -a args <<< "$rule"
      args[0]=-D
      "$cmd" -w "${args[@]}" || true
    done < <("$cmd" -w -S INPUT 2>/dev/null | grep -- "-j $chain\$" || true)
  done
  cilium::etcd::_unlock_firewall
}

# Removes the etcd firewall chain and the INPUT jumps to it.
# Example: 'cilium::remove::firewall'
cilium::remove::firewall() {
  local chain=CILIUM-SNAP-ETCD cmd rule
  local -a args

  cilium::etcd::_lock_firewall
  for cmd in iptables ip6tables; do
    command -v "$cmd" >/dev/null 2>&1 || continue
    while IFS= read -r rule; do
      read -r -a args <<< "$rule"
      args[0]=-D
      "$cmd" -w "${args[@]}" || true
    done < <("$cmd" -w -S INPUT 2>/dev/null | grep -- "-j $chain\$" || true)
    "$cmd" -w -F "$chain" 2>/dev/null || true
    "$cmd" -w -X "$chain" 2>/dev/null || true
  done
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
