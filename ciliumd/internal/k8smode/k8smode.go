// Package k8smode supports running cilium-agent in Kubernetes mode without
// cilium-operator: it hands out the per-node pod CIDRs the operator's
// cluster-pool allocator would, and collects CiliumNodes of deleted nodes.
package k8smode

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/netip"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"github.com/canonical/cilium-snap/ciliumd/internal/config"
	"github.com/canonical/cilium-snap/ciliumd/internal/gc"
	"github.com/canonical/cilium-snap/ciliumd/internal/ipam"
	"github.com/canonical/cilium-snap/ciliumd/internal/kube"
	"github.com/canonical/cilium-snap/ciliumd/internal/store"
)

const pollInterval = 5 * time.Second

var ciliumNodesGVR = schema.GroupVersionResource{Group: "cilium.io", Version: "v2", Resource: "ciliumnodes"}

// Cluster is the Kubernetes API access ciliumd needs in Kubernetes mode.
type Cluster struct {
	ciliumNodes dynamic.ResourceInterface
	nodes       kubernetes.Interface
}

// NewCluster returns a Cluster for the API server at cfg.
func NewCluster(cfg *rest.Config) (*Cluster, error) {
	dyn, err := dynamic.NewForConfig(cfg)
	if err != nil {
		return nil, err
	}
	core, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return nil, err
	}
	return &Cluster{
		ciliumNodes: dyn.Resource(ciliumNodesGVR),
		nodes:       core,
	}, nil
}

// podCIDRsPatch is the JSON merge patch that sets the pod CIDR of a CiliumNode.
func podCIDRsPatch(cidr string) ([]byte, error) {
	return json.Marshal(map[string]any{
		"spec": map[string]any{"ipam": map[string]any{"podCIDRs": []string{cidr}}},
	})
}

// ensurePodCIDR sets spec.ipam.podCIDRs of the CiliumNode of node to the
// result of claim when empty, or verifies an existing pod CIDR via verify
// without mutating etcd.
func (c *Cluster) ensurePodCIDR(ctx context.Context, log *slog.Logger, node string, verify func(existing string) error, claim func() (string, error)) error {
	obj, err := c.ciliumNodes.Get(ctx, node, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil // the agent has not registered yet
	}
	if err != nil {
		return err
	}
	if cidrs, _, _ := unstructured.NestedStringSlice(obj.Object, "spec", "ipam", "podCIDRs"); len(cidrs) > 0 {
		return verify(cidrs[0])
	}
	cidr, err := claim()
	if err != nil {
		return err
	}
	patch, err := podCIDRsPatch(cidr)
	if err != nil {
		return err
	}
	if _, err := c.ciliumNodes.Patch(ctx, node, types.MergePatchType, patch, metav1.PatchOptions{}); err != nil {
		return err
	}
	log.Info("set CiliumNode pod CIDR", "node", node, "cidr", cidr)
	return nil
}

// Run keeps the pod CIDR of the CiliumNode of node set to the node's IPAM
// claim until ctx is done. A missing kubeconfig is waited for, not an error.
func Run(ctx context.Context, log *slog.Logger, cfg config.Config, s store.Store, node string) error {
	restCfg, err := kube.Wait(ctx, log, cfg.K8sKubeconfig)
	if err != nil {
		return nil
	}
	c, err := NewCluster(restCfg)
	if err != nil {
		return err
	}
	verify := func(existing string) error {
		return verifyExistingPodCIDR(ctx, s, node, cfg.IPv4Range, existing)
	}
	claim := func() (string, error) {
		local, err := ipam.LocalPrefixes()
		if err != nil {
			return "", err
		}
		return ipam.Claim(ctx, s, node, cfg.IPv4Range, local)
	}

	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()
	for {
		if err := c.ensurePodCIDR(ctx, log, node, verify, claim); err != nil && ctx.Err() == nil {
			log.Error("cannot set CiliumNode pod CIDR", "node", node, "error", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

func verifyExistingPodCIDR(ctx context.Context, s store.Store, node, override, existing string) error {
	if override != "" {
		want, err := netip.ParsePrefix(override)
		if err != nil || !want.Addr().Is4() {
			return fmt.Errorf("invalid ipv4-range %q", override)
		}
		if existing != want.Masked().String() {
			return fmt.Errorf("CiliumNode %s has podCIDR %s but ipv4-range is %s; release/delete CiliumNode or restore ipv4-range", node, existing, want.Masked())
		}
	}
	stored, err := ipam.Show(ctx, s, node, "node-cidr")
	if err != nil {
		return fmt.Errorf("CiliumNode %s has podCIDR %s but etcd claim lookup failed: %w", node, existing, err)
	}
	if existing != stored {
		return fmt.Errorf("CiliumNode %s has podCIDR %s but etcd claim is %s; release/delete CiliumNode or restore ipv4-range", node, existing, stored)
	}
	return nil
}

// GCKinds returns the garbage collection kinds of Kubernetes mode: IPAM claims
// of nodes without a CiliumNode (never ownNode's) and CiliumNodes without a
// Node. CiliumIdentity CRs are not collected here: safe deletion requires
// Cilium's heartbeat-marking and resourceVersion coordination.
func (c *Cluster) GCKinds(ctx context.Context, s store.Store, ownNode string) []gc.Kind {
	live := func(node string) (bool, error) {
		_, err := c.ciliumNodes.Get(ctx, node, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			return false, nil
		}
		return err == nil, err
	}
	return []gc.Kind{gc.ClaimKind(s, ownNode, live), c.ciliumNodeKind()}
}

// ciliumNodeKind collects CiliumNodes whose Node is gone. The token is the
// CiliumNode UID, so a CiliumNode re-created in between is not deleted.
func (c *Cluster) ciliumNodeKind() gc.Kind {
	return gc.Kind{
		Name: "ciliumnode",
		Candidates: func(ctx context.Context) (map[string]string, error) {
			nodes, err := c.nodes.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
			if err != nil {
				return nil, err
			}
			exists := make(map[string]bool, len(nodes.Items))
			for _, n := range nodes.Items {
				exists[n.Name] = true
			}
			cns, err := c.ciliumNodes.List(ctx, metav1.ListOptions{})
			if err != nil {
				return nil, err
			}
			candidates := map[string]string{}
			for _, cn := range cns.Items {
				if !exists[cn.GetName()] {
					candidates[cn.GetName()] = string(cn.GetUID())
				}
			}
			return candidates, nil
		},
		Delete: func(ctx context.Context, name, uid string) (bool, error) {
			precondition := types.UID(uid)
			err := c.ciliumNodes.Delete(ctx, name, metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &precondition}})
			if apierrors.IsNotFound(err) || apierrors.IsConflict(err) {
				return false, nil
			}
			if err != nil {
				return false, fmt.Errorf("delete CiliumNode %s: %w", name, err)
			}
			return true, nil
		},
	}
}
