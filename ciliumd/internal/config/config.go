// Package config reads the ciliumd configuration from the environment that
// the snap wrappers export.
package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/canonical/cilium-snap/ciliumd/internal/k8ssnap"
)

const (
	ModeStandalone = "standalone"
	ModeKubernetes = "kubernetes"
)

// Config is the ciliumd configuration.
type Config struct {
	Mode              string
	RoutingMode       string
	PodCIDR           string
	ServiceCIDR       string
	IPv4Range         string
	NativeRoutingCIDR string
	ClusterName       string
	ClusterID         uint32
	K8sKubeconfig     string
	EtcdEndpoint      string
	NodeName          string
	K8sSnapArgsDir    string
	NodeCIDRMask      int
	GCInterval        time.Duration
	PoliciesDir       string
	PoliciesRejected  string
}

// FromEnv reads the configuration from the process environment.
func FromEnv() (Config, error) {
	return fromLookup(os.Getenv, os.Hostname)
}

func fromLookup(env func(string) string, hostname func() (string, error)) (Config, error) {
	str := func(key, def string) string {
		if v := env(key); v != "" {
			return v
		}
		return def
	}
	c := Config{
		Mode:              str("MODE", ModeStandalone),
		RoutingMode:       env("ROUTING_MODE"),
		PodCIDR:           env("POD_CIDR"),
		ServiceCIDR:       env("SERVICE_CIDR"),
		IPv4Range:         env("IPV4_RANGE"),
		NativeRoutingCIDR: env("NATIVE_ROUTING_CIDR"),
		ClusterName:       str("CLUSTER_NAME", "default"),
		K8sKubeconfig:     str("K8S_KUBECONFIG", "/etc/kubernetes/kubelet.conf"),
		EtcdEndpoint:      str("ETCD_ENDPOINT", "http://127.0.0.1:2479"),
		K8sSnapArgsDir:    str("K8S_SNAP_ARGS_DIR", k8ssnap.DefaultArgsDir),
	}
	if c.Mode != ModeStandalone && c.Mode != ModeKubernetes {
		return Config{}, fmt.Errorf("invalid MODE %q: want %s or %s", c.Mode, ModeStandalone, ModeKubernetes)
	}

	var err error
	if c.NodeCIDRMask, err = strconv.Atoi(str("NODE_CIDR_MASK", "24")); err != nil {
		return Config{}, fmt.Errorf("invalid NODE_CIDR_MASK: %w", err)
	}
	if c.NodeCIDRMask < 16 || c.NodeCIDRMask > 30 {
		return Config{}, fmt.Errorf("invalid NODE_CIDR_MASK %d: want 16-30", c.NodeCIDRMask)
	}
	// Cilium caps cluster-id at 255 (MaxConnectedClusters) and rejects the
	// agent's config above it; keep ciliumd in step so a bad value fails
	// here instead of crash-looping only the agent.
	clusterID, err := strconv.ParseUint(str("CLUSTER_ID", "0"), 10, 8)
	if err != nil {
		return Config{}, fmt.Errorf("invalid CLUSTER_ID (0-255): %w", err)
	}
	c.ClusterID = uint32(clusterID)
	if c.GCInterval, err = time.ParseDuration(str("GC_INTERVAL", "15m")); err != nil {
		return Config{}, fmt.Errorf("invalid GC_INTERVAL: %w", err)
	}
	if c.GCInterval <= 0 {
		return Config{}, fmt.Errorf("invalid GC_INTERVAL %s: must be positive", c.GCInterval)
	}

	if common := env("SNAP_COMMON"); common != "" {
		c.PoliciesDir = str("POLICIES_DIR", filepath.Join(common, "policies"))
		c.PoliciesRejected = str("POLICIES_REJECTED_DIR", filepath.Join(common, "policies-rejected"))
	} else {
		c.PoliciesDir = env("POLICIES_DIR")
		c.PoliciesRejected = env("POLICIES_REJECTED_DIR")
	}

	if c.NodeName, err = k8ssnap.NodeName(env, c.K8sSnapArgsDir, hostname); err != nil {
		return Config{}, err
	}
	return c, nil
}
