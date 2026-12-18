package ipam

import (
	"context"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/canonical/cilium-snap/ciliumd/internal/store"
)

func pfx(s string) netip.Prefix { return netip.MustParsePrefix(s) }

func pfxs(s ...string) []netip.Prefix {
	out := make([]netip.Prefix, len(s))
	for i, v := range s {
		out[i] = pfx(v)
	}
	return out
}

func TestCarve(t *testing.T) {
	base := pfx("10.20.0.0/16")
	tests := []struct {
		name string
		used []netip.Prefix
		want string
	}{
		{"first free", nil, "10.20.0.0/24"},
		{"skips used", pfxs("10.20.0.0/24", "10.20.1.0/24"), "10.20.2.0/24"},
		{"skips partial overlap", pfxs("10.20.0.128/25"), "10.20.1.0/24"},
		{"skips larger forbidden", pfxs("10.20.0.0/23"), "10.20.2.0/24"},
		{"ignores outside", pfxs("192.168.0.0/16"), "10.20.0.0/24"},
		{"fills a gap", pfxs("10.20.0.0/24", "10.20.2.0/24"), "10.20.1.0/24"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Carve(base, 24, tt.used)
			if err != nil || got.String() != tt.want {
				t.Fatalf("Carve = %v, %v; want %s", got, err, tt.want)
			}
		})
	}
}

func TestCarveExhausted(t *testing.T) {
	_, err := Carve(pfx("10.20.0.0/23"), 24, pfxs("10.20.0.0/24", "10.20.1.0/24"))
	if err == nil || err.Error() != "ipam pool 10.20.0.0/23 exhausted" {
		t.Fatalf("err = %v", err)
	}
	if _, err := Carve(pfx("10.20.0.0/24"), 23, nil); err == nil {
		t.Fatal("mask shorter than the pool must fail")
	}
}

func initPool(t *testing.T, s store.Store) {
	t.Helper()
	if _, err := Init(context.Background(), s, t.TempDir(), InitOptions{PodCIDR: "10.20.0.0/16", ServiceCIDR: "10.152.183.0/24", NodeCIDRMask: 24}); err != nil {
		t.Fatal(err)
	}
}

func TestClaimUninitialised(t *testing.T) {
	_, err := Claim(context.Background(), store.NewFake(), "n1", "", nil)
	if err != ErrNotInitialised {
		t.Fatalf("err = %v", err)
	}
}

func TestClaimCarvesAndIsIdempotent(t *testing.T) {
	ctx := context.Background()
	s := store.NewFake()
	initPool(t, s)

	got := map[string]string{}
	for _, n := range []string{"n1", "n2", "n3"} {
		c, err := Claim(ctx, s, n, "", nil)
		if err != nil {
			t.Fatal(err)
		}
		got[n] = c
	}
	if got["n1"] != "10.20.0.0/24" || got["n2"] != "10.20.1.0/24" || got["n3"] != "10.20.2.0/24" {
		t.Fatalf("claims = %v", got)
	}

	_, rev, _, _ := s.Get(ctx, ClaimPrefix+"n2")
	again, err := Claim(ctx, s, "n2", "", nil)
	if err != nil || again != got["n2"] {
		t.Fatalf("repeat claim = %q, %v", again, err)
	}
	if _, rev2, _, _ := s.Get(ctx, ClaimPrefix+"n2"); rev2 <= rev {
		t.Errorf("repeat claim did not bump ModRev (%d -> %d)", rev, rev2)
	}

	if err := Release(ctx, s, "n2"); err != nil {
		t.Fatal(err)
	}
	reused, err := Claim(ctx, s, "n4", "", nil)
	if err != nil || reused != got["n2"] {
		t.Fatalf("claim after release = %q, %v; want the freed %s", reused, err, got["n2"])
	}
}

func TestClaimAvoidsForbidden(t *testing.T) {
	s := store.NewFake()
	initPool(t, s)
	got, err := Claim(context.Background(), s, "n1", "", pfxs("10.20.0.0/24", "10.20.1.128/25"))
	if err != nil || got != "10.20.2.0/24" {
		t.Fatalf("Claim = %q, %v; want 10.20.2.0/24", got, err)
	}
}

func TestClaimOverride(t *testing.T) {
	ctx := context.Background()
	s := store.NewFake()
	initPool(t, s)
	if _, err := Claim(ctx, s, "n1", "10.20.5.0/24", nil); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name, rng string
		local     []netip.Prefix
		wantErr   string
	}{
		{"other node", "10.20.5.128/25", nil, "overlaps node n1: 10.20.5.0/24"},
		{"service", "10.152.183.0/25", nil, "overlaps service CIDR"},
		{"local interface", "10.20.9.0/24", pfxs("10.20.9.0/24"), "overlaps local interface 10.20.9.0/24"},
		{"outside pool", "192.168.0.0/24", nil, "outside pod CIDR 10.20.0.0/16"},
		{"invalid", "nonsense", nil, "invalid range"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Claim(ctx, s, "n2", tt.rng, tt.local)
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("err = %v, want substring %q", err, tt.wantErr)
			}
		})
	}
	if _, _, found, _ := s.Get(ctx, ClaimPrefix+"n2"); found {
		t.Error("rejected override left a claim behind")
	}

	// The node's own range may be re-claimed and changed.
	if got, err := Claim(ctx, s, "n1", "10.20.5.0/24", nil); err != nil || got != "10.20.5.0/24" {
		t.Fatalf("re-claim = %q, %v", got, err)
	}
	if got, err := Claim(ctx, s, "n1", "10.20.6.0/24", nil); err != nil || got != "10.20.6.0/24" {
		t.Fatalf("change = %q, %v", got, err)
	}
	if _, err := Claim(ctx, s, "n1", "10.20.0.0/15", nil); err == nil || !strings.Contains(err.Error(), "outside pod CIDR 10.20.0.0/16") {
		t.Fatalf("broader than pool = %v, want outside pod CIDR error", err)
	}
}

func TestClaimInvalidOwnClaim(t *testing.T) {
	ctx := context.Background()
	s := store.NewFake()
	initPool(t, s)
	_ = s.Put(ctx, ClaimPrefix+"n2", "10.20.0.0/24")

	tests := []struct{ name, claim, reason string }{
		{"outside pool", "192.168.0.0/24", "outside pod CIDR 10.20.0.0/16"},
		{"overlaps other node", "10.20.0.128/25", "overlaps node n2"},
		{"unparsable", "garbage", "unparsable"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_ = s.Put(ctx, ClaimPrefix+"n1", tt.claim)
			_, err := Claim(ctx, s, "n1", "", nil)
			want := "claim " + tt.claim + " for node n1 is invalid (" + tt.reason
			if err == nil || !strings.Contains(err.Error(), want) ||
				!strings.HasSuffix(err.Error(), "): run cilium-snap.ciliumctl ipam release --node n1") {
				t.Fatalf("err = %v, want %q", err, want)
			}
		})
	}

	_ = s.Put(ctx, ClaimPrefix+"n1", "10.20.7.0/24")
	if _, err := Claim(ctx, s, "n1", "", pfxs("10.20.7.0/24")); err == nil || !strings.Contains(err.Error(), "overlaps local interface") {
		t.Fatalf("claim overlapping a local interface: err = %v", err)
	}
}

func TestReleaseDeletesNodeRecords(t *testing.T) {
	ctx := context.Background()
	s := store.NewFake()
	initPool(t, s)
	_ = s.Put(ctx, ClaimPrefix+"n1", "10.20.0.0/24")
	for _, k := range []string{"cilium/state/nodes/v1/default/n1", "cilium/state/nodes/v1/other/n1", "cilium/state/nodes/v1/default/n10", "cilium/state/nodes/v1/default/xn1"} {
		_ = s.Put(ctx, k, "{}")
	}
	if err := Release(ctx, s, "n1"); err != nil {
		t.Fatal(err)
	}
	left, _ := s.List(ctx, "cilium/state/nodes/v1/")
	if len(left) != 2 || left[0].Key != "cilium/state/nodes/v1/default/n10" || left[1].Key != "cilium/state/nodes/v1/default/xn1" {
		t.Fatalf("remaining node records: %v", left)
	}
	if _, _, found, _ := s.Get(ctx, ClaimPrefix+"n1"); found {
		t.Error("claim not deleted")
	}
}

func TestShow(t *testing.T) {
	ctx := context.Background()
	s := store.NewFake()
	if _, err := Show(ctx, s, "n1", "pod-cidr"); err != ErrNotInitialised {
		t.Fatalf("err = %v", err)
	}
	initPool(t, s)
	_, _ = Claim(ctx, s, "n1", "", nil)
	for field, want := range map[string]string{"pod-cidr": "10.20.0.0/16", "service-cidr": "10.152.183.0/24", "node-cidr": "10.20.0.0/24"} {
		if got, err := Show(ctx, s, "n1", field); err != nil || got != want {
			t.Errorf("Show %s = %q, %v; want %q", field, got, err, want)
		}
	}
	if _, err := Show(ctx, s, "n2", "node-cidr"); err == nil {
		t.Error("node without claim must fail")
	}
	if _, err := Show(ctx, s, "n1", "bogus"); err == nil {
		t.Error("unknown field must fail")
	}
}

func TestInitSourcePrecedence(t *testing.T) {
	ctx := context.Background()
	args := t.TempDir()
	write := func(name, content string) {
		if err := os.WriteFile(filepath.Join(args, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("kube-proxy", "--cluster-cidr=\"10.1.0.0/16\"\n")
	write("kube-apiserver", "--service-cluster-ip-range=10.152.183.0/24\n")

	t.Run("k8s snap files", func(t *testing.T) {
		cfg, err := Init(ctx, store.NewFake(), args, InitOptions{})
		if err != nil || cfg != (PoolConfig{PodCIDR: "10.1.0.0/16", ServiceCIDR: "10.152.183.0/24", NodeCIDRMask: 24}) {
			t.Fatalf("Init = %+v, %v", cfg, err)
		}
	})
	t.Run("options win", func(t *testing.T) {
		cfg, err := Init(ctx, store.NewFake(), args, InitOptions{PodCIDR: "172.16.0.0/12", ServiceCIDR: "192.168.0.0/16", NodeCIDRMask: 26})
		if err != nil || cfg != (PoolConfig{PodCIDR: "172.16.0.0/12", ServiceCIDR: "192.168.0.0/16", NodeCIDRMask: 26}) {
			t.Fatalf("Init = %+v, %v", cfg, err)
		}
	})
	t.Run("fallback", func(t *testing.T) {
		cfg, err := Init(ctx, store.NewFake(), t.TempDir(), InitOptions{})
		if err != nil || cfg != (PoolConfig{PodCIDR: "10.20.0.0/16", NodeCIDRMask: 24}) {
			t.Fatalf("Init = %+v, %v", cfg, err)
		}
	})
	t.Run("existing kept unless forced", func(t *testing.T) {
		s := store.NewFake()
		first, _ := Init(ctx, s, args, InitOptions{})
		kept, err := Init(ctx, s, args, InitOptions{PodCIDR: "172.16.0.0/12"})
		if err != nil || kept != first {
			t.Fatalf("Init over existing = %+v, %v; want unchanged %+v", kept, err, first)
		}
		forced, err := Init(ctx, s, args, InitOptions{Force: true, PodCIDR: "172.16.0.0/12"})
		if err != nil || forced.PodCIDR != "172.16.0.0/12" {
			t.Fatalf("forced Init = %+v, %v", forced, err)
		}
		if _, err := Claim(ctx, s, "n1", "", nil); err != nil {
			t.Fatal(err)
		}
		if _, err := Init(ctx, s, args, InitOptions{Force: true, PodCIDR: "172.16.0.0/12"}); err != nil {
			t.Fatalf("idempotent forced Init with claims failed: %v", err)
		}
		if _, err := Init(ctx, s, args, InitOptions{Force: true, PodCIDR: "10.99.0.0/16"}); err == nil || !strings.Contains(err.Error(), "while claims exist (n1)") {
			t.Fatalf("forced Init changing pool with claims = %v, want claims-exist error", err)
		}
	})
}

func TestInitValidation(t *testing.T) {
	tests := []struct {
		name string
		o    InitOptions
	}{
		{"bad pod CIDR", InitOptions{PodCIDR: "nope"}},
		{"ipv6 pod CIDR", InitOptions{PodCIDR: "fd00::/64"}},
		{"bad service CIDR", InitOptions{PodCIDR: "10.20.0.0/16", ServiceCIDR: "nope"}},
		{"overlap", InitOptions{PodCIDR: "10.20.0.0/16", ServiceCIDR: "10.20.5.0/24"}},
		{"mask too small", InitOptions{PodCIDR: "10.20.0.0/16", NodeCIDRMask: 15}},
		{"mask too large", InitOptions{PodCIDR: "10.20.0.0/16", NodeCIDRMask: 31}},
		{"mask shorter than pool", InitOptions{PodCIDR: "10.20.0.0/20", NodeCIDRMask: 16}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := store.NewFake()
			if _, err := Init(context.Background(), s, t.TempDir(), tt.o); err == nil {
				t.Fatal("expected error")
			}
			if _, _, found, _ := s.Get(context.Background(), ConfigKey); found {
				t.Error("invalid config was stored")
			}
		})
	}
}

// raceStore injects a conflicting claim into the second claim listing, which
// is the post-write confirm re-check in Claim: it simulates a node that carved
// the same block after the mutex lease expired mid-claim.
type raceStore struct {
	store.Store
	lists int
}

func (r *raceStore) List(ctx context.Context, prefix string) ([]store.KV, error) {
	kvs, err := r.Store.List(ctx, prefix)
	if err != nil || prefix != ClaimPrefix {
		return kvs, err
	}
	r.lists++
	if r.lists == 2 {
		if err := r.Store.Put(ctx, ClaimPrefix+"racer", "10.20.0.0/24"); err != nil {
			return nil, err
		}
		kvs, err = r.Store.List(ctx, prefix)
	}
	return kvs, err
}

func TestClaimLockLossDropsConflictingClaim(t *testing.T) {
	ctx := context.Background()
	s := store.NewFake()
	initPool(t, s)

	if _, err := Claim(ctx, &raceStore{Store: s}, "me", "", nil); err == nil {
		t.Fatal("expected error for a block carved concurrently by another node")
	}
	if _, _, found, _ := s.Get(ctx, ClaimPrefix+"me"); found {
		t.Fatal("conflicting claim kept in etcd")
	}
	if _, _, found, _ := s.Get(ctx, ClaimPrefix+"racer"); !found {
		t.Fatal("the racing node's claim was deleted")
	}
}

func TestInitRaceKeepsWinner(t *testing.T) {
	ctx := context.Background()
	s := store.NewFake()
	cfg, err := Init(ctx, s, t.TempDir(), InitOptions{PodCIDR: "10.20.0.0/16", NodeCIDRMask: 24})
	if err != nil {
		t.Fatal(err)
	}
	// A second Init after the config exists (same values, discovered again)
	// must keep the stored configuration untouched.
	again, err := Init(ctx, s, t.TempDir(), InitOptions{PodCIDR: "10.20.0.0/16", NodeCIDRMask: 24})
	if err != nil || again != cfg {
		t.Fatalf("raced Init = %+v, %v; want %+v", again, err, cfg)
	}
}
