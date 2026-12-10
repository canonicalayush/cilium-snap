// Package k8smode supports running cilium-agent in Kubernetes mode without
// cilium-operator: it hands out the per-node pod CIDRs the operator's
// cluster-pool allocator would, and collects CiliumNodes of deleted nodes.
package k8smode

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strconv"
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

var (
	ciliumIdentitiesGVR = schema.GroupVersionResource{Group: "cilium.io", Version: "v2", Resource: "ciliumidentities"}
	ciliumEndpointsGVR  = schema.GroupVersionResource{Group: "cilium.io", Version: "v2", Resource: "ciliumendpoints"}
)

// Cluster is the Kubernetes API access ciliumd needs in Kubernetes mode.
type Cluster struct {
	ciliumNodes      dynamic.ResourceInterface
	ciliumIdentities dynamic.ResourceInterface
	ciliumEndpoints  dynamic.ResourceInterface
	nodes            kubernetes.Interface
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
		ciliumNodes:      dyn.Resource(ciliumNodesGVR),
		ciliumIdentities: dyn.Resource(ciliumIdentitiesGVR),
		ciliumEndpoints:  dyn.Resource(ciliumEndpointsGVR),
		nodes:            core,
	}, nil
}

// podCIDRsPatch is the JSON merge patch that sets the pod CIDR of a CiliumNode.
func podCIDRsPatch(cidr string) ([]byte, error) {
	return json.Marshal(map[string]any{
		"spec": map[string]any{"ipam": map[string]any{"podCIDRs": []string{cidr}}},
	})
}

// ensurePodCIDR sets spec.ipam.podCIDRs of the CiliumNode of node to the
// result of claim, or returns an error if the CiliumNode already has a
// different pod CIDR.
func (c *Cluster) ensurePodCIDR(ctx context.Context, log *slog.Logger, node string, claim func() (string, error)) error {
	obj, err := c.ciliumNodes.Get(ctx, node, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil // the agent has not registered yet
	}
	if err != nil {
		return err
	}
	cidr, err := claim()
	if err != nil {
		return err
	}
	if cidrs, _, _ := unstructured.NestedStringSlice(obj.Object, "spec", "ipam", "podCIDRs"); len(cidrs) > 0 {
		if cidrs[0] != cidr {
			return fmt.Errorf("CiliumNode %s has podCIDR %s but etcd claim is %s; release/delete CiliumNode or restore ipv4-range", node, cidrs[0], cidr)
		}
		return nil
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
		if err := c.ensurePodCIDR(ctx, log, node, claim); err != nil && ctx.Err() == nil {
			log.Error("cannot set CiliumNode pod CIDR", "node", node, "error", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

// GCKinds returns the garbage collection kinds of Kubernetes mode: IPAM claims
// of nodes without a CiliumNode (never ownNode's), CiliumNodes without a Node,
// and CiliumIdentities referenced by no CiliumEndpoint. ctx bounds the API
// calls of the returned kinds' liveness checks.
func (c *Cluster) GCKinds(ctx context.Context, s store.Store, ownNode string) []gc.Kind {
	live := func(node string) (bool, error) {
		_, err := c.ciliumNodes.Get(ctx, node, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			return false, nil
		}
		return err == nil, err
	}
	return []gc.Kind{gc.ClaimKind(s, ownNode, live), c.ciliumNodeKind(), c.ciliumIdentityKind()}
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

// ciliumIdentityKind collects CiliumIdentities that no CiliumEndpoint
// references. The agent names identities after their numeric ID, which is
// what CiliumEndpoint's status.identity.id carries. The token is the
// identity UID, so an identity re-created in between is not deleted. Delete
// re-checks the references first: a pod can start using the identity after
// the scan (the same race the upstream operator has; Kubernetes has no
// reference-preconditioned delete), and the agent re-creates identity CRs it
// still allocates, but not deleting at all is cheaper.
func (c *Cluster) ciliumIdentityKind() gc.Kind {
	identityReferences := func(ctx context.Context) (map[string]bool, error) {
		eps, err := c.ciliumEndpoints.List(ctx, metav1.ListOptions{})
		if err != nil {
			return nil, fmt.Errorf("list CiliumEndpoints: %w", err)
		}
		referenced := map[string]bool{}
		for _, ep := range eps.Items {
			if id, _, _ := unstructured.NestedInt64(ep.Object, "status", "identity", "id"); id != 0 {
				referenced[strconv.FormatInt(id, 10)] = true
			}
		}
		return referenced, nil
	}
	return gc.Kind{
		Name: "ciliumidentity",
		Candidates: func(ctx context.Context) (map[string]string, error) {
			ids, err := c.ciliumIdentities.List(ctx, metav1.ListOptions{})
			if err != nil {
				return nil, err
			}
			referenced, err := identityReferences(ctx)
			if err != nil {
				return nil, err
			}
			candidates := map[string]string{}
			for _, id := range ids.Items {
				if !referenced[id.GetName()] {
					candidates[id.GetName()] = string(id.GetUID())
				}
			}
			return candidates, nil
		},
		Delete: func(ctx context.Context, name, uid string) (bool, error) {
			referenced, err := identityReferences(ctx)
			if err != nil {
				return false, err
			}
			if referenced[name] {
				return false, nil
			}
			precondition := types.UID(uid)
			err = c.ciliumIdentities.Delete(ctx, name, metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &precondition}})
			if apierrors.IsNotFound(err) || apierrors.IsConflict(err) {
				return false, nil
			}
			if err != nil {
				return false, fmt.Errorf("delete CiliumIdentity %s: %w", name, err)
			}
			return true, nil
		},
	}
}
