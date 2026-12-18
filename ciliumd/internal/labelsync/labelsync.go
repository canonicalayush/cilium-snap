// Package labelsync gives the endpoints of the local pods their identity
// labels. cilium-agent runs without Kubernetes integration and would leave
// every endpoint with reserved:init, which is default-deny.
package labelsync

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/fields"
	klabels "k8s.io/apimachinery/pkg/labels"
	"k8s.io/client-go/informers"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/cache"

	"github.com/canonical/cilium-snap/ciliumd/internal/agentapi"
	"github.com/canonical/cilium-snap/ciliumd/internal/config"
	"github.com/canonical/cilium-snap/ciliumd/internal/kube"
	"github.com/canonical/cilium-snap/ciliumd/internal/labels"
)

const (
	resyncInterval = 30 * time.Second
	reservedInit   = "reserved:init"
)

// Reconcile patches the endpoints belonging to local pods so that their
// identity labels match the pods' labels. Endpoints carrying Kubernetes
// external-identifiers are matched by namespace/name (verified against IP when
// present); endpoints without external-identifiers fall back to unambiguous
// IPv4 matching. Endpoints that match no active pod are left alone.
func Reconcile(ctx context.Context, log *slog.Logger, api agentapi.Client, pods []*corev1.Pod, cluster string) error {
	byName := map[string]*corev1.Pod{}
	byIP := map[string]*corev1.Pod{}
	ambiguousIP := map[string]bool{}
	recordIP := func(ip string, pod *corev1.Pod) {
		if ip == "" {
			return
		}
		if prev, exists := byIP[ip]; exists && prev != pod {
			ambiguousIP[ip] = true
			return
		}
		byIP[ip] = pod
	}
	for _, pod := range pods {
		if pod.Spec.HostNetwork || pod.DeletionTimestamp != nil ||
			pod.Status.Phase == corev1.PodSucceeded || pod.Status.Phase == corev1.PodFailed {
			continue
		}
		byName[pod.Namespace+"/"+pod.Name] = pod
		recordIP(pod.Status.PodIP, pod)
		for _, ip := range pod.Status.PodIPs {
			recordIP(ip.IP, pod)
		}
	}

	eps, err := api.Endpoints(ctx)
	if err != nil {
		return err
	}
	var errs []error
	for _, ep := range eps {
		if ep.IPv4 == "" {
			continue
		}
		var pod *corev1.Pod
		if ep.K8sNamespace != "" && ep.K8sPodName != "" {
			p := byName[ep.K8sNamespace+"/"+ep.K8sPodName]
			if p != nil && podMatchesIP(p, ep.IPv4) {
				pod = p
			}
		} else if !ambiguousIP[ep.IPv4] {
			pod = byIP[ep.IPv4]
		}
		if pod == nil {
			continue
		}
		if err := syncEndpoint(ctx, log, api, ep, pod, cluster); err != nil {
			errs = append(errs, fmt.Errorf("endpoint %d (%s/%s): %w", ep.ID, pod.Namespace, pod.Name, err))
		}
	}
	return errors.Join(errs...)
}

func podMatchesIP(pod *corev1.Pod, ip string) bool {
	if pod.Status.PodIP == "" && len(pod.Status.PodIPs) == 0 {
		return true
	}
	if pod.Status.PodIP == ip {
		return true
	}
	for _, pip := range pod.Status.PodIPs {
		if pip.IP == ip {
			return true
		}
	}
	return false
}

func inSync(ep agentapi.Endpoint, desired []string) bool {
	if slices.Contains(ep.Security, reservedInit) {
		return false
	}
	got := slices.Sorted(slices.Values(ep.Security))
	return slices.Equal(got, desired)
}

func syncEndpoint(ctx context.Context, log *slog.Logger, api agentapi.Client, ep agentapi.Endpoint, pod *corev1.Pod, cluster string) error {
	desired, err := labels.PodIdentityLabels(pod, cluster)
	if err != nil {
		return err
	}
	if inSync(ep, desired) {
		return nil
	}
	log.Info("setting endpoint labels", "endpoint", ep.ID, "pod", pod.Namespace+"/"+pod.Name, "labels", desired)
	if err := api.PatchLabels(ctx, ep.ID, desired); err != nil {
		return err
	}
	ep, err = api.Endpoint(ctx, ep.ID)
	if err != nil {
		return err
	}
	if !slices.Contains(ep.Security, reservedInit) {
		return nil
	}
	// A patch that adds and deletes nothing clears reserved:init.
	if err := api.PatchLabels(ctx, ep.ID, desired); err != nil {
		return err
	}
	if ep, err = api.Endpoint(ctx, ep.ID); err != nil {
		return err
	}
	if slices.Contains(ep.Security, reservedInit) {
		return errors.New("reserved:init remains after two label patches")
	}
	return nil
}

// Run reconciles the endpoints against the pods scheduled on this node, on
// every pod event and every 30 seconds, until ctx is done. A missing
// kubeconfig is waited for, not an error.
func Run(ctx context.Context, log *slog.Logger, cfg config.Config, api agentapi.Client) error {
	restCfg, err := kube.Wait(ctx, log, cfg.K8sKubeconfig)
	if err != nil {
		return nil
	}
	client, err := kubernetes.NewForConfig(restCfg)
	if err != nil {
		return err
	}

	factory := informers.NewSharedInformerFactoryWithOptions(client, 0,
		informers.WithTweakListOptions(func(o *metav1.ListOptions) {
			o.FieldSelector = fields.OneTermEqualSelector("spec.nodeName", cfg.NodeName).String()
		}))
	informer := factory.Core().V1().Pods()
	trigger := make(chan struct{}, 1)
	notify := func() {
		select {
		case trigger <- struct{}{}:
		default:
		}
	}
	if _, err := informer.Informer().AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc:    func(any) { notify() },
		UpdateFunc: func(_, _ any) { notify() },
		DeleteFunc: func(any) { notify() },
	}); err != nil {
		return err
	}
	factory.Start(ctx.Done())
	if !cache.WaitForCacheSync(ctx.Done(), informer.Informer().HasSynced) {
		return nil
	}
	ticker := time.NewTicker(resyncInterval)
	defer ticker.Stop()
	for {
		pods, err := informer.Lister().List(klabels.Everything())
		if err == nil {
			err = Reconcile(ctx, log, api, pods, cfg.ClusterName)
		}
		if err != nil {
			log.Error("label sync failed", "error", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-trigger:
		case <-ticker.C:
		}
	}
}
