package config

import (
	"os"
	"testing"
	"time"
)

func lookup(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func hostname() (string, error) { return "Node1", nil }

func TestDefaults(t *testing.T) {
	c, err := fromLookup(lookup(map[string]string{"SNAP_COMMON": "/c", "K8S_SNAP_ARGS_DIR": t.TempDir()}), hostname)
	if err != nil {
		t.Fatal(err)
	}
	if c.Mode != ModeStandalone || c.NodeCIDRMask != 24 || c.GCInterval != 15*time.Minute ||
		c.EtcdEndpoint != "http://127.0.0.1:2479" || c.ClusterName != "default" || c.ClusterID != 0 ||
		c.PoliciesDir != "/c/policies" || c.PoliciesRejected != "/c/policies-rejected" ||
		c.K8sKubeconfig != "/etc/kubernetes/kubelet.conf" || c.NodeName != "node1" {
		t.Errorf("unexpected defaults: %+v", c)
	}
}

func TestInvalid(t *testing.T) {
	for _, env := range []map[string]string{
		{"MODE": "bogus"},
		{"NODE_CIDR_MASK": "x"},
		{"NODE_CIDR_MASK": "0"},
		{"NODE_CIDR_MASK": "15"},
		{"NODE_CIDR_MASK": "31"},
		{"NODE_CIDR_MASK": "-1"},
		{"GC_INTERVAL": "soon"},
		{"GC_INTERVAL": "0s"},
		{"CLUSTER_ID": "abc"},
		{"CLUSTER_ID": "256"},
	} {
		env["K8S_SNAP_ARGS_DIR"] = os.TempDir()
		if _, err := fromLookup(lookup(env), hostname); err == nil {
			t.Errorf("%v: expected error", env)
		}
	}
}
