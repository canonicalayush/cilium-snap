package labelsync

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/cilium/cilium/pkg/labelsfilter"

	"github.com/canonical/cilium-snap/ciliumd/internal/agentapi"
)

var discard = slog.New(slog.DiscardHandler)

func TestMain(m *testing.M) {
	if err := labelsfilter.ParseLabelPrefixCfg(discard, nil, nil, ""); err != nil {
		panic(err)
	}
	os.Exit(m.Run())
}

// fakeAgent mimics the agent: a patch sets the user labels; reserved:init is
// cleared by the first patch that changes nothing.
type fakeAgent struct {
	eps     map[int64]*agentapi.Endpoint
	patches map[int64][][]string
}

func newFakeAgent(eps ...agentapi.Endpoint) *fakeAgent {
	f := &fakeAgent{eps: map[int64]*agentapi.Endpoint{}, patches: map[int64][][]string{}}
	for i := range eps {
		f.eps[eps[i].ID] = &eps[i]
	}
	return f
}

func (f *fakeAgent) Endpoints(context.Context) ([]agentapi.Endpoint, error) {
	var out []agentapi.Endpoint
	for _, e := range f.eps {
		out = append(out, *e)
	}
	return out, nil
}

func (f *fakeAgent) Endpoint(_ context.Context, id int64) (agentapi.Endpoint, error) {
	e, ok := f.eps[id]
	if !ok {
		return agentapi.Endpoint{}, fmt.Errorf("endpoint %d not found", id)
	}
	return *e, nil
}

func (f *fakeAgent) PatchLabels(_ context.Context, id int64, user []string) error {
	e := f.eps[id]
	f.patches[id] = append(f.patches[id], user)
	current := slices.DeleteFunc(slices.Clone(e.Security), func(l string) bool { return l == reservedInit })
	changed := !slices.Equal(slices.Sorted(slices.Values(current)), slices.Sorted(slices.Values(user)))
	if slices.Contains(e.Security, reservedInit) && changed {
		e.Security = append(slices.Clone(user), reservedInit)
	} else {
		e.Security = slices.Clone(user)
	}
	return nil
}

func testPod(ip string, lbls map[string]string) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "p", Namespace: "default", Labels: lbls},
		Spec:       corev1.PodSpec{ServiceAccountName: "default"},
		Status:     corev1.PodStatus{PodIP: ip, PodIPs: []corev1.PodIP{{IP: ip}}},
	}
}

func appLabels(app string) []string {
	return []string{
		"k8s:app=" + app,
		"k8s:io.cilium.k8s.namespace.labels.kubernetes.io/metadata.name=default",
		"k8s:io.cilium.k8s.policy.cluster=c1",
		"k8s:io.cilium.k8s.policy.serviceaccount=default",
		"k8s:io.kubernetes.pod.namespace=default",
	}
}

func TestReconcileClearsReservedInit(t *testing.T) {
	api := newFakeAgent(agentapi.Endpoint{ID: 7, IPv4: "10.1.0.5", Security: []string{reservedInit}})
	pods := []*corev1.Pod{testPod("10.1.0.5", map[string]string{"app": "foo"})}

	if err := Reconcile(context.Background(), discard, api, pods, "c1"); err != nil {
		t.Fatal(err)
	}
	if n := len(api.patches[7]); n != 2 {
		t.Fatalf("%d patches, want 2", n)
	}
	for _, p := range api.patches[7] {
		if !slices.Equal(p, appLabels("foo")) {
			t.Errorf("patch labels = %q", p)
		}
	}
	if slices.Contains(api.eps[7].Security, reservedInit) {
		t.Error("reserved:init not cleared")
	}

	if err := Reconcile(context.Background(), discard, api, pods, "c1"); err != nil {
		t.Fatal(err)
	}
	if n := len(api.patches[7]); n != 2 {
		t.Errorf("synced endpoint was patched again: %d patches", n)
	}
}

func TestReconcileLabelChange(t *testing.T) {
	api := newFakeAgent(agentapi.Endpoint{ID: 7, IPv4: "10.1.0.5", Security: appLabels("foo")})
	pods := []*corev1.Pod{testPod("10.1.0.5", map[string]string{"app": "bar"})}

	if err := Reconcile(context.Background(), discard, api, pods, "c1"); err != nil {
		t.Fatal(err)
	}
	if len(api.patches[7]) != 1 || !slices.Equal(api.patches[7][0], appLabels("bar")) {
		t.Fatalf("patches = %q, want one patch to app=bar", api.patches[7])
	}
}

func TestReconcileLeavesUnmatchedEndpoints(t *testing.T) {
	hostPod := testPod("10.1.0.6", nil)
	hostPod.Spec.HostNetwork = true
	donePod := testPod("10.1.0.7", nil)
	donePod.Status.Phase = corev1.PodSucceeded
	noIP := testPod("", nil)

	api := newFakeAgent(
		agentapi.Endpoint{ID: 1, IPv4: "10.1.0.99", Security: []string{reservedInit}}, // no pod
		agentapi.Endpoint{ID: 2, IPv4: "10.1.0.6", Security: []string{reservedInit}},  // host network pod
		agentapi.Endpoint{ID: 3, IPv4: "10.1.0.7", Security: []string{reservedInit}},  // finished pod
		agentapi.Endpoint{ID: 4, IPv4: "", Security: []string{"reserved:host"}},       // host endpoint
	)
	if err := Reconcile(context.Background(), discard, api, []*corev1.Pod{hostPod, donePod, noIP}, "c1"); err != nil {
		t.Fatal(err)
	}
	if len(api.patches) != 0 {
		t.Fatalf("unexpected patches: %v", api.patches)
	}
}

type stickyInit struct{ *fakeAgent }

func (s stickyInit) PatchLabels(_ context.Context, id int64, user []string) error {
	s.patches[id] = append(s.patches[id], user)
	s.eps[id].Security = append(slices.Clone(user), reservedInit)
	return nil
}

func TestReconcileReportsPersistentReservedInit(t *testing.T) {
	api := stickyInit{newFakeAgent(agentapi.Endpoint{ID: 7, IPv4: "10.1.0.5", Security: []string{reservedInit}})}
	pods := []*corev1.Pod{testPod("10.1.0.5", map[string]string{"app": "foo"})}
	if err := Reconcile(context.Background(), discard, api, pods, "c1"); err == nil {
		t.Fatal("expected an error when reserved:init survives two patches")
	}
	if n := len(api.patches[7]); n != 2 {
		t.Fatalf("%d patches, want 2", n)
	}
}

func TestReconcileSkipsTerminatingAndIPCollisions(t *testing.T) {
	now := metav1.Now()
	terminating := testPod("10.1.0.5", map[string]string{"app": "old"})
	terminating.Name = "old-pod"
	terminating.DeletionTimestamp = &now

	replacement := testPod("10.1.0.5", map[string]string{"app": "new"})
	replacement.Name = "new-pod"

	t.Run("external-identifiers prevent stale IP reuse match", func(t *testing.T) {
		stale := testPod("10.1.0.5", map[string]string{"app": "privileged"})
		stale.Name = "stale-pod"
		api := newFakeAgent(agentapi.Endpoint{
			ID:           9,
			IPv4:         "10.1.0.5",
			K8sNamespace: "default",
			K8sPodName:   "new-pod",
			Security:     []string{reservedInit},
		})
		// Informer still has stale-pod at 10.1.0.5 and has not seen new-pod yet.
		if err := Reconcile(context.Background(), discard, api, []*corev1.Pod{stale}, "c1"); err != nil {
			t.Fatal(err)
		}
		if len(api.patches) != 0 {
			t.Fatalf("stale pod labels applied to new pod endpoint: %v", api.patches)
		}
	})

	t.Run("terminating pod is ignored in favor of replacement", func(t *testing.T) {
		api := newFakeAgent(agentapi.Endpoint{
			ID:           10,
			IPv4:         "10.1.0.5",
			K8sNamespace: "default",
			K8sPodName:   "new-pod",
			Security:     []string{reservedInit},
		})
		if err := Reconcile(context.Background(), discard, api, []*corev1.Pod{terminating, replacement}, "c1"); err != nil {
			t.Fatal(err)
		}
		if len(api.patches[10]) != 2 || !slices.Equal(api.patches[10][0], appLabels("new")) {
			t.Fatalf("patches = %v, want new pod labels", api.patches[10])
		}
	})

	t.Run("ambiguous IP without external-identifiers is skipped", func(t *testing.T) {
		podA := testPod("10.1.0.8", map[string]string{"app": "a"})
		podA.Name = "a"
		podB := testPod("10.1.0.8", map[string]string{"app": "b"})
		podB.Name = "b"
		api := newFakeAgent(agentapi.Endpoint{ID: 11, IPv4: "10.1.0.8", Security: []string{reservedInit}})
		if err := Reconcile(context.Background(), discard, api, []*corev1.Pod{podA, podB}, "c1"); err != nil {
			t.Fatal(err)
		}
		if len(api.patches) != 0 {
			t.Fatalf("ambiguous IP was patched: %v", api.patches)
		}
	})
}
