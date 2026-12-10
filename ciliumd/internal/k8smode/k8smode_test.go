package k8smode

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"slices"
	"testing"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	kubefake "k8s.io/client-go/kubernetes/fake"

	"github.com/canonical/cilium-snap/ciliumd/internal/gc"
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
			ciliumNodesGVR:      "CiliumNodeList",
			ciliumIdentitiesGVR: "CiliumIdentityList",
			ciliumEndpointsGVR:  "CiliumEndpointList",
		}, cilium...)
	var objs []runtime.Object
	for _, n := range nodes {
		objs = append(objs, &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: n}})
	}
	return &Cluster{
		ciliumNodes:      dyn.Resource(ciliumNodesGVR),
		ciliumIdentities: dyn.Resource(ciliumIdentitiesGVR),
		ciliumEndpoints:  dyn.Resource(ciliumEndpointsGVR),
		nodes:            kubefake.NewSimpleClientset(objs...),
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

	t.Run("sets the claim when empty", func(t *testing.T) {
		c, dyn := newCluster([]runtime.Object{ciliumNode("n1", "u1")})
		if err := c.ensurePodCIDR(ctx, discard, "n1", claim); err != nil {
			t.Fatal(err)
		}
		obj, _ := c.ciliumNodes.Get(ctx, "n1", metav1.GetOptions{})
		cidrs, _, _ := unstructured.NestedStringSlice(obj.Object, "spec", "ipam", "podCIDRs")
		if !slices.Equal(cidrs, []string{"10.20.1.0/24"}) || patchCount(dyn) != 1 {
			t.Fatalf("podCIDRs = %v after %d patches", cidrs, patchCount(dyn))
		}
	})

	t.Run("already set to matching CIDR: no patch", func(t *testing.T) {
		claimed = 0
		c, dyn := newCluster([]runtime.Object{ciliumNode("n1", "u1", "10.20.1.0/24")})
		if err := c.ensurePodCIDR(ctx, discard, "n1", claim); err != nil {
			t.Fatal(err)
		}
		if claimed != 1 || patchCount(dyn) != 0 {
			t.Fatalf("claimed %d times, %d patches", claimed, patchCount(dyn))
		}
	})

	t.Run("already set to different CIDR: returns error and no patch", func(t *testing.T) {
		claimed = 0
		c, dyn := newCluster([]runtime.Object{ciliumNode("n1", "u1", "10.20.9.0/24")})
		if err := c.ensurePodCIDR(ctx, discard, "n1", claim); err == nil {
			t.Fatal("expected error for mismatched podCIDR")
		}
		if patchCount(dyn) != 0 {
			t.Fatal("patched despite podCIDR mismatch")
		}
	})

	t.Run("CiliumNode not registered yet", func(t *testing.T) {
		claimed = 0
		c, dyn := newCluster(nil)
		if err := c.ensurePodCIDR(ctx, discard, "n1", claim); err != nil {
			t.Fatal(err)
		}
		if claimed != 0 || patchCount(dyn) != 0 {
			t.Fatalf("claimed %d times, %d patches", claimed, patchCount(dyn))
		}
	})

	t.Run("claim failure is reported and nothing is patched", func(t *testing.T) {
		c, dyn := newCluster([]runtime.Object{ciliumNode("n1", "u1")})
		want := errors.New("pool exhausted")
		if err := c.ensurePodCIDR(ctx, discard, "n1", func() (string, error) { return "", want }); !errors.Is(err, want) {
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

func TestCiliumIdentityKind(t *testing.T) {
	newIdentity := func(name, uid string) *unstructured.Unstructured {
		return &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "cilium.io/v2",
			"kind":       "CiliumIdentity",
			"metadata":   map[string]any{"name": name, "uid": uid},
		}}
	}
	newEndpoint := func(name string, identityID int64) *unstructured.Unstructured {
		return &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "cilium.io/v2",
			"kind":       "CiliumEndpoint",
			"metadata":   map[string]any{"name": name, "namespace": "default"},
			"status":     map[string]any{"identity": map[string]any{"id": identityID}},
		}}
	}
	identity := func(t *testing.T, c *Cluster, name string) bool {
		t.Helper()
		_, err := c.ciliumIdentities.Get(ctx, name, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			return false
		}
		if err != nil {
			t.Fatal(err)
		}
		return true
	}

	t.Run("unreferenced identity is a candidate and is deleted in round two", func(t *testing.T) {
		c, _ := newCluster([]runtime.Object{newIdentity("7", "u7"), newIdentity("8", "u8")})
		k := c.ciliumIdentityKind()
		del := func(key, token string) (bool, error) { return k.Delete(ctx, key, token) }
		marks := store.NewFake()
		got, err := k.Candidates(ctx)
		if err != nil || !slices.Equal(slices.Sorted(maps.Keys(got)), []string{"7", "8"}) {
			t.Fatalf("candidates = %v, err %v", got, err)
		}
		if deleted, err := gc.Sweep(ctx, marks, k.Name, got, 0, del); err != nil || len(deleted) != 0 {
			t.Fatalf("round one = %v, %v; want no deletes", deleted, err)
		}
		got, err = k.Candidates(ctx)
		if err != nil {
			t.Fatal(err)
		}
		deleted, err := gc.Sweep(ctx, marks, k.Name, got, 0, del)
		if err != nil || !slices.Equal(deleted, []string{"7", "8"}) {
			t.Fatalf("round two = %v, %v", deleted, err)
		}
		if identity(t, c, "7") {
			t.Fatal("unreferenced CiliumIdentity survived GC")
		}
	})

	t.Run("identity referenced by a CiliumEndpoint is not garbage", func(t *testing.T) {
		c, _ := newCluster([]runtime.Object{newIdentity("7", "u7"), newEndpoint("ep", 7)})
		got, err := c.ciliumIdentityKind().Candidates(ctx)
		if err != nil || len(got) != 0 {
			t.Fatalf("candidates = %v, err %v; want none", got, err)
		}
		if !identity(t, c, "7") {
			t.Fatal("referenced CiliumIdentity vanished")
		}
	})

	t.Run("identity referenced after the scan is not deleted", func(t *testing.T) {
		c, dyn := newCluster([]runtime.Object{newIdentity("7", "u7")})
		k := c.ciliumIdentityKind()
		got, err := k.Candidates(ctx)
		if err != nil || got["7"] != "u7" {
			t.Fatalf("candidates = %v, err %v", got, err)
		}
		// A pod's CiliumEndpoint appears after the round-two scan and before
		// the delete: the re-check inside Delete must skip it.
		eps := dyn.Resource(ciliumEndpointsGVR).Namespace("default")
		if _, err := eps.Create(ctx, newEndpoint("ep", 7), metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
		if deleted, err := k.Delete(ctx, "7", "u7"); err != nil || deleted {
			t.Fatalf("Delete = %v, %v; want skipped", deleted, err)
		}
		if !identity(t, c, "7") {
			t.Fatal("identity referenced after the scan was deleted")
		}
	})

	t.Run("re-created identity is not deleted across rounds", func(t *testing.T) {
		c, dyn := newCluster([]runtime.Object{newIdentity("7", "u-old")})
		k := c.ciliumIdentityKind()
		del := func(key, token string) (bool, error) { return k.Delete(ctx, key, token) }
		marks := store.NewFake()
		got, err := k.Candidates(ctx)
		if err != nil || got["7"] != "u-old" {
			t.Fatalf("candidates = %v, err %v", got, err)
		}
		if deleted, err := gc.Sweep(ctx, marks, k.Name, got, 0, del); err != nil || len(deleted) != 0 {
			t.Fatalf("round one = %v, %v; want only a mark", deleted, err)
		}
		// The agent re-creates the identity between rounds with a new UID.
		_ = c.ciliumIdentities.Delete(ctx, "7", metav1.DeleteOptions{})
		if err := dyn.Tracker().Add(newIdentity("7", "u-new")); err != nil {
			t.Fatal(err)
		}
		got, err = k.Candidates(ctx)
		if err != nil || got["7"] != "u-new" {
			t.Fatalf("candidates = %v, err %v", got, err)
		}
		if deleted, err := gc.Sweep(ctx, marks, k.Name, got, 0, del); err != nil || len(deleted) != 0 {
			t.Fatalf("round two = %v, %v; want the UID change to re-mark, not delete", deleted, err)
		}
		if !identity(t, c, "7") {
			t.Fatal("re-created CiliumIdentity deleted after UID change")
		}
	})
}
