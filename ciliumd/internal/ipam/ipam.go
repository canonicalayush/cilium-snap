// Package ipam carves per-node pod CIDRs out of a cluster pod CIDR and records
// the claims in the key-value store.
package ipam

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/canonical/cilium-snap/ciliumd/internal/k8ssnap"
	"github.com/canonical/cilium-snap/ciliumd/internal/store"
)

const (
	ConfigKey   = "cilium-snap/ipam/config"
	ClaimPrefix = "cilium-snap/ipam/claims/"
	LockName    = "cilium-snap/ipam/lock"

	lockTTL = 10 * time.Second

	// nodesPrefix is where the agent registers its nodes in the kvstore.
	nodesPrefix = "cilium/state/nodes/v1/"

	fallbackPodCIDR = "10.20.0.0/16"
	defaultMask     = 24
	minMask         = 16
	maxMask         = 30
)

// ErrNotInitialised is returned when no pool configuration exists.
var ErrNotInitialised = errors.New("ipam is not initialised: run cilium-snap.setup-etcd on the host serving etcd")

// PoolConfig is the cluster-wide pool configuration stored at ConfigKey.
type PoolConfig struct {
	PodCIDR      string `json:"pod-cidr"`
	ServiceCIDR  string `json:"service-cidr"`
	NodeCIDRMask int    `json:"node-cidr-mask"`
}

// InitOptions are the explicit values for Init; empty fields are discovered.
type InitOptions struct {
	Force        bool
	PodCIDR      string
	ServiceCIDR  string
	NodeCIDRMask int
}

// Init stores the pool configuration unless one exists and o.Force is unset.
// Pod and service CIDR come from o, then the k8s snap arguments in
// k8sSnapArgsDir, then the fallback pod base 10.20.0.0/16 without a service CIDR.
func Init(ctx context.Context, s store.Store, k8sSnapArgsDir string, o InitOptions) (PoolConfig, error) {
	lockCtx, unlock, err := s.Lock(ctx, LockName, lockTTL)
	if err != nil {
		return PoolConfig{}, err
	}
	defer unlock()
	ctx = lockCtx

	if !o.Force {
		if cfg, err := loadConfig(ctx, s); err == nil {
			return cfg, nil
		} else if !errors.Is(err, ErrNotInitialised) {
			return PoolConfig{}, err
		}
	}

	pod, svc, mask := o.PodCIDR, o.ServiceCIDR, o.NodeCIDRMask
	if pod == "" {
		if pod, err = k8ssnap.PodCIDR(k8sSnapArgsDir); err != nil {
			return PoolConfig{}, err
		}
	}
	if svc == "" {
		if svc, err = k8ssnap.ServiceCIDR(k8sSnapArgsDir); err != nil {
			return PoolConfig{}, err
		}
	}
	if pod == "" {
		pod = fallbackPodCIDR
	}
	if mask == 0 {
		mask = defaultMask
	}

	cfg, err := normalise(PoolConfig{PodCIDR: pod, ServiceCIDR: svc, NodeCIDRMask: mask})
	if err != nil {
		return PoolConfig{}, err
	}
	data, err := json.Marshal(cfg)
	if err != nil {
		return PoolConfig{}, err
	}
	if o.Force {
		existing, err := claims(ctx, s)
		if err != nil {
			return PoolConfig{}, err
		}
		if len(existing) > 0 {
			if cur, cerr := loadConfig(ctx, s); cerr == nil && cur == cfg {
				return cfg, nil
			}
			nodes := make([]string, 0, len(existing))
			for n := range existing {
				nodes = append(nodes, n)
			}
			slices.Sort(nodes)
			return PoolConfig{}, fmt.Errorf("cannot change IPAM pool while claims exist (%s); release them first", strings.Join(nodes, ", "))
		}
		return cfg, s.Put(ctx, ConfigKey, string(data))
	}
	created, err := s.PutIfNotExists(ctx, ConfigKey, string(data))
	if err != nil {
		return PoolConfig{}, err
	}
	if !created {
		// The lock lease can expire mid-Init (e.g. an etcd restart); use the
		// configuration that won the race instead of overwriting it.
		return loadConfig(ctx, s)
	}
	return cfg, nil
}

// normalise validates cfg and returns it with canonical CIDR strings.
func normalise(cfg PoolConfig) (PoolConfig, error) {
	base, err := parseIPv4CIDR("pod CIDR", cfg.PodCIDR)
	if err != nil {
		return PoolConfig{}, err
	}
	cfg.PodCIDR = base.String()
	if cfg.ServiceCIDR != "" {
		svc, err := parseIPv4CIDR("service CIDR", cfg.ServiceCIDR)
		if err != nil {
			return PoolConfig{}, err
		}
		if svc.Overlaps(base) {
			return PoolConfig{}, fmt.Errorf("pod CIDR %s overlaps service CIDR %s", base, svc)
		}
		cfg.ServiceCIDR = svc.String()
	}
	if cfg.NodeCIDRMask < minMask || cfg.NodeCIDRMask > maxMask {
		return PoolConfig{}, fmt.Errorf("node CIDR mask %d out of range [%d,%d]", cfg.NodeCIDRMask, minMask, maxMask)
	}
	if cfg.NodeCIDRMask < base.Bits() {
		return PoolConfig{}, fmt.Errorf("node CIDR mask %d is shorter than pod CIDR %s", cfg.NodeCIDRMask, base)
	}
	return cfg, nil
}

func parseIPv4CIDR(what, s string) (netip.Prefix, error) {
	p, err := netip.ParsePrefix(s)
	if err != nil {
		return netip.Prefix{}, fmt.Errorf("invalid %s %q: %w", what, s, err)
	}
	if !p.Addr().Is4() {
		return netip.Prefix{}, fmt.Errorf("invalid %s %q: only IPv4 is supported", what, s)
	}
	return p.Masked(), nil
}

func loadConfig(ctx context.Context, s store.Store) (PoolConfig, error) {
	v, _, found, err := s.Get(ctx, ConfigKey)
	if err != nil {
		return PoolConfig{}, err
	}
	if !found {
		return PoolConfig{}, ErrNotInitialised
	}
	var cfg PoolConfig
	if err := json.Unmarshal([]byte(v), &cfg); err != nil {
		return PoolConfig{}, fmt.Errorf("decode %s: %w", ConfigKey, err)
	}
	return cfg, nil
}

// claims returns the parseable node claims keyed by node name.
func claims(ctx context.Context, s store.Store) (map[string]netip.Prefix, error) {
	kvs, err := s.List(ctx, ClaimPrefix)
	if err != nil {
		return nil, err
	}
	valid := make(map[string]netip.Prefix, len(kvs))
	for _, kv := range kvs {
		if p, err := netip.ParsePrefix(kv.Value); err == nil {
			valid[strings.TrimPrefix(kv.Key, ClaimPrefix)] = p.Masked()
		}
	}
	return valid, nil
}

// conflict returns the reason p collides with another node's claim or a
// forbidden prefix, or "" if it does not.
func conflict(p netip.Prefix, others map[string]netip.Prefix, svc netip.Prefix, local []netip.Prefix) string {
	for node, c := range others {
		if c.Overlaps(p) {
			return fmt.Sprintf("overlaps node %s: %s", node, c)
		}
	}
	if svc.IsValid() && svc.Overlaps(p) {
		return fmt.Sprintf("overlaps service CIDR %s", svc)
	}
	for _, l := range local {
		if l.Overlaps(p) {
			return fmt.Sprintf("overlaps local interface %s", l)
		}
	}
	return ""
}

// Claim returns the pod CIDR of node, creating the claim if needed. A
// non-empty override is claimed verbatim after collision checks; otherwise the
// first free block of the pool is carved. localPrefixes are the prefixes of the
// interfaces of the calling host.
func Claim(ctx context.Context, s store.Store, node, override string, localPrefixes []netip.Prefix) (string, error) {
	lockCtx, unlock, err := s.Lock(ctx, LockName, lockTTL)
	if err != nil {
		return "", err
	}
	defer unlock()
	ctx = lockCtx

	cfg, err := loadConfig(ctx, s)
	if err != nil {
		return "", err
	}
	base, err := netip.ParsePrefix(cfg.PodCIDR)
	if err != nil {
		return "", fmt.Errorf("decode %s: %w", ConfigKey, err)
	}
	var svc netip.Prefix
	if cfg.ServiceCIDR != "" {
		if svc, err = netip.ParsePrefix(cfg.ServiceCIDR); err != nil {
			return "", fmt.Errorf("decode %s: %w", ConfigKey, err)
		}
	}
	all, err := claims(ctx, s)
	if err != nil {
		return "", err
	}
	others := make(map[string]netip.Prefix, len(all))
	for n, c := range all {
		if n != node {
			others[n] = c
		}
	}
	key := ClaimPrefix + node

	// confirm re-checks that no other node claimed an overlapping prefix in
	// the meantime: the mutex lease can expire mid-claim (e.g. while etcd is
	// restarted), letting a second node carve the same block. A claim that
	// lost such a race is dropped rather than kept as a duplicate CIDR.
	confirm := func(p netip.Prefix) error {
		allNow, err := claims(ctx, s)
		if err != nil {
			return err
		}
		delete(allNow, node)
		if reason := conflict(p, allNow, svc, localPrefixes); reason != "" {
			if derr := s.Delete(ctx, key); derr != nil {
				return errors.Join(fmt.Errorf("claim %s %s", p, reason), derr)
			}
			return fmt.Errorf("claim %s %s (claim dropped; fix the conflict and retry)", p, reason)
		}
		return nil
	}

	if override != "" {
		p, err := parseIPv4CIDR("range", override)
		if err != nil {
			return "", err
		}
		if reason := conflict(p, others, svc, localPrefixes); reason != "" {
			return "", fmt.Errorf("range %s %s", p, reason)
		}
		if !base.Contains(p.Addr()) || p.Bits() < base.Bits() {
			return "", fmt.Errorf("range %s outside pod CIDR %s", p, base)
		}
		// Always write to bump ModRev and invalidate any pending GC mark.
		if err := s.Put(ctx, key, p.String()); err != nil {
			return "", err
		}
		if err := confirm(p); err != nil {
			return "", err
		}
		return p.String(), nil
	}

	if v, _, found, err := s.Get(ctx, key); err != nil {
		return "", err
	} else if found {
		p, perr := netip.ParsePrefix(v)
		reason := ""
		switch {
		case perr != nil:
			reason = "unparsable"
		case !base.Contains(p.Addr()) || p.Bits() < base.Bits():
			reason = "outside pod CIDR " + base.String()
		default:
			reason = conflict(p.Masked(), others, svc, localPrefixes)
		}
		if reason != "" {
			return "", fmt.Errorf("claim %s for node %s is invalid (%s): run cilium-snap.ciliumctl ipam release --node %s", v, node, reason, node)
		}
		masked := p.Masked()
		// Refresh the key first so a restarting node bumps ModRev and fences
		// pending GC before confirm linearizes the claim.
		if err := s.Put(ctx, key, masked.String()); err != nil {
			return "", err
		}
		if err := confirm(masked); err != nil {
			return "", err
		}
		return masked.String(), nil
	}

	used := make([]netip.Prefix, 0, len(others)+len(localPrefixes)+1)
	for _, c := range others {
		used = append(used, c)
	}
	if svc.IsValid() {
		used = append(used, svc)
	}
	used = append(used, localPrefixes...)
	p, err := Carve(base, cfg.NodeCIDRMask, used)
	if err != nil {
		return "", err
	}
	if err := s.Put(ctx, key, p.String()); err != nil {
		return "", err
	}
	if err := confirm(p); err != nil {
		return "", err
	}
	return p.String(), nil
}

// Release deletes the claim of node and the node's registrations in the kvstore.
func Release(ctx context.Context, s store.Store, node string) error {
	lockCtx, unlock, err := s.Lock(ctx, LockName, lockTTL)
	if err != nil {
		return err
	}
	defer unlock()
	ctx = lockCtx

	if err := s.Delete(ctx, ClaimPrefix+node); err != nil {
		return err
	}
	kvs, err := s.List(ctx, nodesPrefix)
	if err != nil {
		return err
	}
	for _, kv := range kvs {
		if kv.Key[strings.LastIndexByte(kv.Key, '/')+1:] == node {
			if err := s.Delete(ctx, kv.Key); err != nil {
				return err
			}
		}
	}
	return nil
}

// Show returns one of pod-cidr, service-cidr or node-cidr. The service CIDR is
// empty when the pool has none.
func Show(ctx context.Context, s store.Store, node, field string) (string, error) {
	cfg, err := loadConfig(ctx, s)
	if err != nil {
		return "", err
	}
	switch field {
	case "pod-cidr":
		return cfg.PodCIDR, nil
	case "service-cidr":
		return cfg.ServiceCIDR, nil
	case "node-cidr":
		v, _, found, err := s.Get(ctx, ClaimPrefix+node)
		if err != nil {
			return "", err
		}
		if !found {
			return "", fmt.Errorf("node %s has no claim", node)
		}
		return v, nil
	}
	return "", fmt.Errorf("unknown field %q: want pod-cidr, service-cidr or node-cidr", field)
}

// Carve returns the first block of size /mask in base that overlaps none of used.
func Carve(base netip.Prefix, mask int, used []netip.Prefix) (netip.Prefix, error) {
	if !base.Addr().Is4() || mask < base.Bits() || mask > 32 {
		return netip.Prefix{}, fmt.Errorf("cannot carve /%d blocks out of %s", mask, base)
	}
	step := uint32(1) << (32 - mask)
	first := addrToUint(base.Masked().Addr())
	for i := uint64(0); i < uint64(1)<<(mask-base.Bits()); i++ {
		block := netip.PrefixFrom(uintToAddr(first+uint32(i)*step), mask)
		free := true
		for _, u := range used {
			if u.Overlaps(block) {
				free = false
				break
			}
		}
		if free {
			return block, nil
		}
	}
	return netip.Prefix{}, fmt.Errorf("ipam pool %s exhausted", base)
}

func addrToUint(a netip.Addr) uint32 {
	b := a.As4()
	return uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])
}

func uintToAddr(u uint32) netip.Addr {
	return netip.AddrFrom4([4]byte{byte(u >> 24), byte(u >> 16), byte(u >> 8), byte(u)})
}

// LocalPrefixes returns the IPv4 prefixes of the host's interfaces, ignoring
// loopback and the cilium datapath interfaces.
func LocalPrefixes() ([]netip.Prefix, error) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	var out []netip.Prefix
	for _, ifc := range ifaces {
		if ifc.Name == "lo" || strings.HasPrefix(ifc.Name, "cilium_") || strings.HasPrefix(ifc.Name, "lxc") {
			continue
		}
		addrs, err := ifc.Addrs()
		if err != nil {
			return nil, err
		}
		for _, a := range addrs {
			ipn, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			ip, ok := netip.AddrFromSlice(ipn.IP)
			if !ok || !ip.Unmap().Is4() {
				continue
			}
			ones, bits := ipn.Mask.Size()
			if bits != 32 {
				continue
			}
			out = append(out, netip.PrefixFrom(ip.Unmap(), ones).Masked())
		}
	}
	return out, nil
}
