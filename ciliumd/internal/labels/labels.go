// Package labels derives the Cilium identity labels of a pod.
package labels

import (
	"sort"

	corev1 "k8s.io/api/core/v1"

	k8sUtils "github.com/cilium/cilium/pkg/k8s/utils"
	"github.com/cilium/cilium/pkg/labels"
	"github.com/cilium/cilium/pkg/labelsfilter"
)

// namespaceMetadataName is the label Kubernetes sets on every namespace.
const namespaceMetadataName = "kubernetes.io/metadata.name"

// namespace stands in for the namespace object, which the kubelet cannot
// read: only the automatic kubernetes.io/metadata.name label is known.
type namespace string

func (n namespace) GetName() string { return string(n) }

func (n namespace) GetLabels() map[string]string {
	return map[string]string{namespaceMetadataName: string(n)}
}

// PodIdentityLabels returns the sorted identity labels ("k8s:app=foo", ...)
// Cilium assigns to pod. labelsfilter.ParseLabelPrefixCfg must have been
// called before. Named-port labels are not generated.
func PodIdentityLabels(pod *corev1.Pod, clusterName string) ([]string, error) {
	m := k8sUtils.SanitizePodLabels(pod.Labels, namespace(pod.Namespace), pod.Spec.ServiceAccountName, clusterName)
	identity, _ := labelsfilter.Filter(labels.Map2Labels(m, labels.LabelSourceK8s))
	model := identity.GetModel()
	sort.Strings(model)
	return model, nil
}
