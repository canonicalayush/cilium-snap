package k8smode

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"slices"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	kubefake "k8s.io/client-go/kubernetes/fake"

	"github.com/canonical/cilium-snap/ciliumd/internal/ipam"
	"github.com/canonical/cilium-snap/ciliumd/internal/store"
)

var (
	ctx     = context.Background()
	discard = slog.New(slog.DiscardHandler)
)

func ciliumNode(name, uid string, podCIDRs ...string) *unstructured.Unstructured {
	u := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "cilium.io/v2",
		"kind":       "CiliumNode",
		"metadata":   map[string]any{"name": name, "uid": uid},
		"spec":       map[string]any{"ipam": map[string]any{}},
	}}
	if len(podCIDRs) > 0 {
		_ = unstructured.SetNestedStringSlice(u.Object, podCIDRs, "spec", "ipam", "podCIDRs")
	}
	return u
}

func newCluster(cilium []runtime.Object, nodes ...string) (*Cluster, *dynamicfake.FakeDynamicClient) {
	dyn := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(),
		map[schema.GroupVersionResource]string{
			ciliumNodesGVR: "CiliumNodeList",
		}, cilium...)
	var objs []runtime.Object
	for _, n := range nodes {
		objs = append(objs, &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: n}})
	}
	return &Cluster{
		ciliumNodes: dyn.Resource(ciliumNodesGVR),
		nodes:       kubefake.NewSimpleClientset(objs...),
	}, dyn
}

func patchCount(dyn *dynamicfake.FakeDynamicClient) int {
	n := 0
	for _, a := range dyn.Actions() {
		if a.GetVerb() == "patch" {
			n++
		}
	}
	return n
}

func TestPodCIDRsPatchBody(t *testing.T) {
	got, err := podCIDRsPatch("10.20.1.0/24")
	if err != nil || string(got) != `{"spec":{"ipam":{"podCIDRs":["10.20.1.0/24"]}}}` {
		t.Fatalf("patch = %s, %v", got, err)
	}
}

func TestEnsurePodCIDR(t *testing.T) {
	claimed := 0
	claim := func() (string, error) { claimed++; return "10.20.1.0/24", nil }
	verifyMatch := func(existing string) error {
		if existing != "10.20.1.0/24" {
			return errors.New("mismatch")
		}
		return nil
	}

	t.Run("sets the claim when empty", func(t *testing.T) {
		claimed = 0
		c, dyn := newCluster([]runtime.Object{ciliumNode("n1", "u1")})
		if err := c.ensurePodCIDR(ctx, discard, "n1", verifyMatch, claim); err != nil {
			t.Fatal(err)
		}
		obj, _ := c.ciliumNodes.Get(ctx, "n1", metav1.GetOptions{})
		cidrs, _, _ := unstructured.NestedStringSlice(obj.Object, "spec", "ipam", "podCIDRs")
		if !slices.Equal(cidrs, []string{"10.20.1.0/24"}) || claimed != 1 || patchCount(dyn) != 1 {
			t.Fatalf("podCIDRs = %v, claimed %d, %d patches", cidrs, claimed, patchCount(dyn))
		}
	})

	t.Run("already set to matching CIDR: no claim and no patch", func(t *testing.T) {
		claimed = 0
		c, dyn := newCluster([]runtime.Object{ciliumNode("n1", "u1", "10.20.1.0/24")})
		if err := c.ensurePodCIDR(ctx, discard, "n1", verifyMatch, claim); err != nil {
			t.Fatal(err)
		}
		if claimed != 0 || patchCount(dyn) != 0 {
			t.Fatalf("claimed %d times, %d patches", claimed, patchCount(dyn))
		}
	})

	t.Run("already set to different CIDR: returns error without mutating etcd claim", func(t *testing.T) {
		s := store.NewFake()
		if _, err := ipam.Init(ctx, s, t.TempDir(), ipam.InitOptions{PodCIDR: "10.20.0.0/16", NodeCIDRMask: 24}); err != nil {
			t.Fatal(err)
		}
		if _, err := ipam.Claim(ctx, s, "n1", "10.20.1.0/24", nil); err != nil {
			t.Fatal(err)
		}
		c, dyn := newCluster([]runtime.Object{ciliumNode("n1", "u1", "10.20.1.0/24")})
		verify := func(existing string) error {
			return verifyExistingPodCIDR(ctx, s, "n1", "10.20.9.0/24", existing)
		}
		realClaim := func() (string, error) {
			return ipam.Claim(ctx, s, "n1", "10.20.9.0/24", nil)
		}
		if err := c.ensurePodCIDR(ctx, discard, "n1", verify, realClaim); err == nil {
			t.Fatal("expected error for mismatched ipv4-range")
		}
		if patchCount(dyn) != 0 {
			t.Fatal("patched despite podCIDR mismatch")
		}
		got, err := ipam.Show(ctx, s, "n1", "node-cidr")
		if err != nil || got != "10.20.1.0/24" {
			t.Fatalf("etcd claim mutated to %q, %v; want 10.20.1.0/24", got, err)
		}
	})

	t.Run("CiliumNode not registered yet", func(t *testing.T) {
		claimed = 0
		c, dyn := newCluster(nil)
		if err := c.ensurePodCIDR(ctx, discard, "n1", verifyMatch, claim); err != nil {
			t.Fatal(err)
		}
		if claimed != 0 || patchCount(dyn) != 0 {
			t.Fatalf("claimed %d times, %d patches", claimed, patchCount(dyn))
		}
	})

	t.Run("claim failure is reported and nothing is patched", func(t *testing.T) {
		c, dyn := newCluster([]runtime.Object{ciliumNode("n1", "u1")})
		want := errors.New("pool exhausted")
		if err := c.ensurePodCIDR(ctx, discard, "n1", verifyMatch, func() (string, error) { return "", want }); !errors.Is(err, want) {
			t.Fatalf("err = %v", err)
		}
		if patchCount(dyn) != 0 {
			t.Fatal("patched despite claim failure")
		}
	})
}

func TestCiliumNodeKind(t *testing.T) {
	c, _ := newCluster([]runtime.Object{ciliumNode("alive", "u-alive"), ciliumNode("gone", "u-gone")}, "alive")
	k := c.ciliumNodeKind()

	got, err := k.Candidates(ctx)
	if err != nil || !slices.Equal(slices.Collect(maps.Keys(got)), []string{"gone"}) || got["gone"] != "u-gone" {
		t.Fatalf("candidates = %v, err %v", got, err)
	}
	if deleted, err := k.Delete(ctx, "gone", "u-gone"); err != nil || !deleted {
		t.Fatalf("Delete = %v, %v", deleted, err)
	}
	if deleted, err := k.Delete(ctx, "gone", "u-gone"); err != nil || deleted {
		t.Fatalf("Delete of a missing CiliumNode = %v, %v; want false, nil", deleted, err)
	}
	if _, err := c.ciliumNodes.Get(ctx, "alive", metav1.GetOptions{}); err != nil {
		t.Fatalf("live CiliumNode lost: %v", err)
	}
}

func TestClaimLivenessIsCiliumNodeExistence(t *testing.T) {
	c, _ := newCluster([]runtime.Object{ciliumNode("n1", "u1")})
	s := store.NewFake()
	for _, n := range []string{"me", "n1", "n2"} {
		_ = s.Put(ctx, ipam.ClaimPrefix+n, "10.20.0.0/24")
	}
	// Etcd has no node records in kubernetes mode; liveness comes from the CiliumNodes.
	got, err := c.GCKinds(ctx, s, "me")[0].Candidates(ctx)
	if err != nil || !slices.Equal(slices.Collect(maps.Keys(got)), []string{ipam.ClaimPrefix + "n2"}) {
		t.Fatalf("candidates = %v, err %v", got, err)
	}
}
