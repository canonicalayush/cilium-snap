package labels

import (
	"log/slog"
	"os"
	"slices"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/cilium/cilium/pkg/labelsfilter"
)

func TestMain(m *testing.M) {
	if err := labelsfilter.ParseLabelPrefixCfg(slog.New(slog.DiscardHandler), nil, nil, ""); err != nil {
		panic(err)
	}
	os.Exit(m.Run())
}

func pod(ns, sa string, lbls map[string]string) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "p", Namespace: ns, Labels: lbls},
		Spec:       corev1.PodSpec{ServiceAccountName: sa},
	}
}

func TestPodIdentityLabels(t *testing.T) {
	tests := []struct {
		name string
		pod  *corev1.Pod
		want []string
	}{
		{
			"app label, service account and namespace",
			pod("default", "builder", map[string]string{"app": "foo"}),
			[]string{
				"k8s:app=foo",
				"k8s:io.cilium.k8s.namespace.labels.kubernetes.io/metadata.name=default",
				"k8s:io.cilium.k8s.policy.cluster=c1",
				"k8s:io.cilium.k8s.policy.serviceaccount=builder",
				"k8s:io.kubernetes.pod.namespace=default",
			},
		},
		{
			"kubernetes internal labels are excluded",
			pod("kube-system", "", map[string]string{
				"app.kubernetes.io/name":             "dns",
				"pod-template-hash":                  "abc",
				"controller-revision-hash":           "def",
				"statefulset.kubernetes.io/pod-name": "dns-0",
				"topology.kubernetes.io/zone":        "z1",
			}),
			[]string{
				"k8s:app.kubernetes.io/name=dns",
				"k8s:io.cilium.k8s.namespace.labels.kubernetes.io/metadata.name=kube-system",
				"k8s:io.cilium.k8s.policy.cluster=c1",
				"k8s:io.kubernetes.pod.namespace=kube-system",
			},
		},
		{
			"cilium owned labels cannot be forged",
			pod("default", "sa", map[string]string{"io.cilium.k8s.policy.cluster": "evil", "io.kubernetes.pod.namespace": "kube-system"}),
			[]string{
				"k8s:io.cilium.k8s.namespace.labels.kubernetes.io/metadata.name=default",
				"k8s:io.cilium.k8s.policy.cluster=c1",
				"k8s:io.cilium.k8s.policy.serviceaccount=sa",
				"k8s:io.kubernetes.pod.namespace=default",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := PodIdentityLabels(tt.pod, "c1")
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(got, tt.want) {
				t.Fatalf("got\n%q\nwant\n%q", got, tt.want)
			}
		})
	}
}
