// Package k8ssnap reads configuration that the k8s snap writes on every node.
package k8ssnap

import (
	"bufio"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// DefaultArgsDir is where the k8s snap keeps the arguments of its services.
const DefaultArgsDir = "/var/snap/k8s/common/args"

// ParseArgsFile parses a k8s snap service arguments file. Each line is
// --key="value" or --key=value; the leading dashes are dropped from the key.
func ParseArgsFile(path string) (map[string]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	args := map[string]string{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if !strings.HasPrefix(line, "--") {
			continue
		}
		key, value, _ := strings.Cut(strings.TrimLeft(line, "-"), "=")
		args[key] = unquote(strings.TrimSpace(value))
	}
	return args, sc.Err()
}

func unquote(s string) string {
	if len(s) >= 2 && (s[0] == '"' || s[0] == '\'') && s[len(s)-1] == s[0] {
		return s[1 : len(s)-1]
	}
	return s
}

// flag returns the value of a flag in a service arguments file, or "" if the
// file or the flag is absent.
func flag(argsDir, service, name string) (string, error) {
	args, err := ParseArgsFile(filepath.Join(argsDir, service))
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return args[name], nil
}

// PodCIDR returns the first CIDR of --cluster-cidr in args/kube-proxy, or ""
// if the node has none.
func PodCIDR(argsDir string) (string, error) {
	v, err := flag(argsDir, "kube-proxy", "cluster-cidr")
	first, _, _ := strings.Cut(v, ",")
	return strings.TrimSpace(first), err
}

// ServiceCIDR returns the first CIDR of --service-cluster-ip-range in
// args/kube-apiserver, or "" if the node is not a control plane node.
func ServiceCIDR(argsDir string) (string, error) {
	v, err := flag(argsDir, "kube-apiserver", "service-cluster-ip-range")
	first, _, _ := strings.Cut(v, ",")
	return strings.TrimSpace(first), err
}

// NodeName returns the Kubernetes node name: $NODE_NAME, else
// --hostname-override from args/kubelet, else the lower-cased hostname.
func NodeName(env func(string) string, argsDir string, hostname func() (string, error)) (string, error) {
	if n := env("NODE_NAME"); n != "" {
		return n, nil
	}
	n, err := flag(argsDir, "kubelet", "hostname-override")
	if err != nil {
		return "", err
	}
	if n != "" {
		return n, nil
	}
	h, err := hostname()
	if err != nil {
		return "", fmt.Errorf("hostname: %w", err)
	}
	return strings.ToLower(h), nil
}
