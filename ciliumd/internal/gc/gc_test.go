package gc

import (
	"context"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/canonical/cilium-snap/ciliumd/internal/store"
)

var (
	ctx     = context.Background()
	discard = slog.New(slog.DiscardHandler)
)

func mustPut(t *testing.T, s store.Store, k, v string) {
	t.Helper()
	if err := s.Put(ctx, k, v); err != nil {
		t.Fatal(err)
	}
}

func keys(t *testing.T, s store.Store, prefix string) []string {
	t.Helper()
	kvs, err := s.List(ctx, prefix)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]string, len(kvs))
	for i, kv := range kvs {
		out[i] = kv.Key
	}
	return out
}

func TestSweepTwoRounds(t *testing.T) {
	s := store.NewFake()
	var deleteCalls []string
	del := func(key, token string) (bool, error) {
		deleteCalls = append(deleteCalls, key+"@"+token)
		return true, nil
	}

	// Round 1 only marks.
	got, err := Sweep(ctx, s, "k", map[string]string{"a": "1", "b/c": "1"}, 0, del)
	if err != nil || len(got) != 0 || len(deleteCalls) != 0 {
		t.Fatalf("round 1: deleted %v, calls %v, err %v", got, deleteCalls, err)
	}
	if m := keys(t, s, MarkPrefix); !slices.Equal(m, []string{MarkPrefix + "k/a", MarkPrefix + "k/b/c"}) {
		t.Fatalf("marks after round 1: %v", m)
	}

	// Round 2: "a" unchanged is deleted; "b/c" changed token is re-marked; "d" is new.
	got, err = Sweep(ctx, s, "k", map[string]string{"a": "1", "b/c": "2", "d": "1"}, 0, del)
	if err != nil || !slices.Equal(got, []string{"a"}) || !slices.Equal(deleteCalls, []string{"a@1"}) {
		t.Fatalf("round 2: deleted %v, calls %v, err %v", got, deleteCalls, err)
	}
	if m := keys(t, s, MarkPrefix); !slices.Equal(m, []string{MarkPrefix + "k/b/c", MarkPrefix + "k/d"}) {
		t.Fatalf("marks after round 2: %v", m)
	}

	// Round 3: "d" is no longer a candidate, so its mark goes; "b/c" now confirmed.
	got, err = Sweep(ctx, s, "k", map[string]string{"b/c": "2"}, 0, del)
	if err != nil || !slices.Equal(got, []string{"b/c"}) {
		t.Fatalf("round 3: deleted %v, err %v", got, err)
	}
	if m := keys(t, s, MarkPrefix); len(m) != 0 {
		t.Fatalf("marks after round 3: %v", m)
	}
}

func TestSweepKeepsOtherKindsMarks(t *testing.T) {
	s := store.NewFake()
	mustPut(t, s, MarkPrefix+"other/x", "1")
	if _, err := Sweep(ctx, s, "k", nil, 0, nil); err != nil {
		t.Fatal(err)
	}
	if m := keys(t, s, MarkPrefix); !slices.Equal(m, []string{MarkPrefix + "other/x"}) {
		t.Fatalf("marks: %v", m)
	}
}

func TestSweepChangedCandidateIsNotDeleted(t *testing.T) {
	s := store.NewFake()
	del := func(string, string) (bool, error) { return false, nil } // guarded delete lost the race
	_, _ = Sweep(ctx, s, "k", map[string]string{"a": "1"}, 0, del)
	got, err := Sweep(ctx, s, "k", map[string]string{"a": "1"}, 0, del)
	if err != nil || len(got) != 0 {
		t.Fatalf("deleted %v, err %v", got, err)
	}
	if m := keys(t, s, MarkPrefix); len(m) != 0 {
		t.Fatalf("stale mark left behind: %v", m)
	}
}

func TestSweepMinAge(t *testing.T) {
	s := store.NewFake()
	del := func(string, string) (bool, error) { return true, nil }
	minAge := 25 * time.Millisecond

	if got, err := Sweep(ctx, s, "k", map[string]string{"a": "1"}, minAge, del); err != nil || len(got) != 0 {
		t.Fatalf("round 1: deleted %v, err %v", got, err)
	}
	// Immediate second round must not delete before minAge elapses.
	if got, err := Sweep(ctx, s, "k", map[string]string{"a": "1"}, minAge, del); err != nil || len(got) != 0 {
		t.Fatalf("round 2 before minAge: deleted %v, err %v", got, err)
	}
	time.Sleep(minAge + 5*time.Millisecond)
	if got, err := Sweep(ctx, s, "k", map[string]string{"a": "1"}, minAge, del); err != nil || !slices.Equal(got, []string{"a"}) {
		t.Fatalf("round 3 after minAge: deleted %v, err %v", got, err)
	}
}

const (
	masters = "cilium/state/identities/v1/id/"
	slaves  = "cilium/state/identities/v1/value/"
)

func TestIdentityCandidates(t *testing.T) {
	s := store.NewFake()
	// 300 is in use.
	mustPut(t, s, masters+"300", "k8s:app=a;")
	mustPut(t, s, slaves+"k8s:app=a;/10.0.0.1", "300")
	// 301 has labels with '/', in use by two nodes.
	mustPut(t, s, masters+"301", "k8s:io.cilium.k8s.namespace.labels.kubernetes.io/metadata.name=x;")
	mustPut(t, s, slaves+"k8s:io.cilium.k8s.namespace.labels.kubernetes.io/metadata.name=x;/10.0.0.1", "301")
	mustPut(t, s, slaves+"k8s:io.cilium.k8s.namespace.labels.kubernetes.io/metadata.name=x;/10.0.0.2", "301")
	// 302's label string is a prefix of 303's; only 303 is in use.
	mustPut(t, s, masters+"302", "k8s:a=b")
	mustPut(t, s, masters+"303", "k8s:a=b/c")
	mustPut(t, s, slaves+"k8s:a=b/c/10.0.0.1", "303")
	// 304 only has a slave for another id with the same labels.
	mustPut(t, s, masters+"304", "k8s:app=stale;")
	mustPut(t, s, slaves+"k8s:app=stale;/10.0.0.1", "999")
	// Unused but outside the allocatable range or not an id.
	mustPut(t, s, masters+"1", "reserved:host")
	mustPut(t, s, masters+"65536", "k8s:app=big;")
	mustPut(t, s, masters+"abc", "k8s:app=junk;")
	// Unused 65001 at the top of the range.
	mustPut(t, s, masters+"65001", "k8s:app=gone;")

	got, err := IdentityCandidates(ctx, s, 0)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{masters + "302", masters + "304", masters + "65001"}
	if !slices.Equal(slices.Sorted(maps.Keys(got)), want) {
		t.Fatalf("candidates = %v, want %v", got, want)
	}
	_, rev, _, _ := s.Get(ctx, masters+"65001")
	if got[masters+"65001"] != strconv.FormatInt(rev, 10) {
		t.Errorf("token = %q, want mod revision %d", got[masters+"65001"], rev)
	}

	// Nonzero cluster-id uses [clusterID<<16, (clusterID<<16)|65535].
	mustPut(t, s, masters+"131073", "k8s:app=c2;")
	gotC2, err := IdentityCandidates(ctx, s, 2)
	if err != nil || !slices.Equal(slices.Sorted(maps.Keys(gotC2)), []string{masters + "131073"}) {
		t.Fatalf("cluster 2 candidates = %v, err %v", gotC2, err)
	}
}

func TestIdentityGCTwoRoundsAndGuard(t *testing.T) {
	s := store.NewFake()
	mustPut(t, s, masters+"65001", "k8s:app=gone;")
	mustPut(t, s, masters+"65002", "k8s:app=used;")
	mustPut(t, s, slaves+"k8s:app=used;/10.0.0.1", "65002")
	kinds := []Kind{IdentityKind(s, 0)}

	if err := Once(ctx, discard, s, 0, kinds); err != nil {
		t.Fatal(err)
	}
	if k := keys(t, s, masters); len(k) != 2 {
		t.Fatalf("masters after one round: %v", k)
	}
	if err := Once(ctx, discard, s, 0, kinds); err != nil {
		t.Fatal(err)
	}
	if k := keys(t, s, masters); !slices.Equal(k, []string{masters + "65002"}) {
		t.Fatalf("masters after two rounds: %v", k)
	}

	// A master rewritten between the rounds is not deleted.
	mustPut(t, s, masters+"65003", "k8s:app=late;")
	_ = Once(ctx, discard, s, 0, kinds)
	mustPut(t, s, masters+"65003", "k8s:app=late;")
	_ = Once(ctx, discard, s, 0, kinds)
	if k := keys(t, s, masters); !slices.Contains(k, masters+"65003") {
		t.Fatalf("rewritten master was deleted: %v", k)
	}
}

func TestClaimCandidates(t *testing.T) {
	s := store.NewFake()
	for _, n := range []string{"own", "alive", "dead"} {
		mustPut(t, s, "cilium-snap/ipam/claims/"+n, "10.20.0.0/24")
	}
	mustPut(t, s, "cilium/state/nodes/v1/default/alive", "{}")

	got, err := ClaimCandidates(ctx, s, "own", nil)
	if err != nil || !slices.Equal(slices.Sorted(maps.Keys(got)), []string{"cilium-snap/ipam/claims/dead"}) {
		t.Fatalf("candidates = %v, err %v", got, err)
	}

	live := func(node string) (bool, error) { return node == "alive", nil }
	got, err = ClaimCandidates(ctx, s, "own", live)
	if err != nil || !slices.Equal(slices.Sorted(maps.Keys(got)), []string{"cilium-snap/ipam/claims/dead"}) {
		t.Fatalf("kubernetes candidates = %v, err %v", got, err)
	}
	// A node with a kvstore record stays live even when k8sLive returns false;
	// a node live only in k8s also stays live.
	mustPut(t, s, "cilium-snap/ipam/claims/k8s-only", "10.20.1.0/24")
	k8sOnly := func(node string) (bool, error) { return node == "k8s-only", nil }
	got, err = ClaimCandidates(ctx, s, "own", k8sOnly)
	if err != nil || !slices.Equal(slices.Sorted(maps.Keys(got)), []string{"cilium-snap/ipam/claims/dead"}) {
		t.Fatalf("mode-independent candidates = %v, err %v", got, err)
	}
}

func TestClaimGC(t *testing.T) {
	s := store.NewFake()
	mustPut(t, s, "cilium-snap/ipam/claims/smoke-dead", "10.20.9.0/24")
	kinds := []Kind{ClaimKind(s, "me", nil)}
	_ = Once(ctx, discard, s, 0, kinds)
	_ = Once(ctx, discard, s, 0, kinds)
	if k := keys(t, s, "cilium-snap/ipam/claims/"); len(k) != 0 {
		t.Fatalf("claims: %v", k)
	}
}

func TestOnceSkipsWhenLocked(t *testing.T) {
	s := store.NewFake()
	_, unlock, ok, err := s.TryLock(ctx, GCLockName, lockTTL)
	if !ok || err != nil {
		t.Fatal(ok, err)
	}
	called := false
	k := Kind{Name: "k", Candidates: func(context.Context) (map[string]string, error) {
		called = true
		return nil, nil
	}}
	if err := Once(ctx, discard, s, 0, []Kind{k}); err != nil || called {
		t.Fatalf("Once under a held lock: err %v, ran %v", err, called)
	}
	unlock()
	if err := Once(ctx, discard, s, 0, []Kind{k}); err != nil || !called {
		t.Fatalf("Once after unlock: err %v, ran %v", err, called)
	}
}
