package k8ssnap

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func writeArgs(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestParseArgsFile(t *testing.T) {
	dir := t.TempDir()
	writeArgs(t, dir, "x", "# comment\n--quoted=\"a b\"\n--plain=c\n--single='d'\n\n--empty=\n--spaced value\n--spaced-quoted \"e f\"\n--feature-gates AllAlpha=true\n--cidr=\"10.1.0.0/16,fd01::/108\"\n")
	got, err := ParseArgsFile(filepath.Join(dir, "x"))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"quoted": "a b", "plain": "c", "single": "d", "empty": "", "spaced": "value", "spaced-quoted": "e f", "feature-gates": "AllAlpha=true", "cidr": "10.1.0.0/16,fd01::/108"}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s: got %q, want %q", k, got[k], v)
		}
	}
}

func TestCIDRs(t *testing.T) {
	dir := t.TempDir()
	if v, err := PodCIDR(dir); v != "" || err != nil {
		t.Errorf("PodCIDR without args file = %q, %v; want empty", v, err)
	}
	if v, err := ServiceCIDR(dir); v != "" || err != nil {
		t.Errorf("ServiceCIDR without args file = %q, %v; want empty", v, err)
	}

	writeArgs(t, dir, "kube-proxy", "--cluster-cidr=\"10.1.0.0/16,fd01::/108\"\n--other=x\n")
	writeArgs(t, dir, "kube-apiserver", "--service-cluster-ip-range=10.152.183.0/24\n")
	if v, err := PodCIDR(dir); v != "10.1.0.0/16" || err != nil {
		t.Errorf("PodCIDR = %q, %v; want first CIDR of the list", v, err)
	}
	if v, err := ServiceCIDR(dir); v != "10.152.183.0/24" || err != nil {
		t.Errorf("ServiceCIDR = %q, %v", v, err)
	}
	writeArgs(t, dir, "kube-proxy", "--cluster-cidr=\"fd01::/108,10.2.0.0/16\"\n")
	writeArgs(t, dir, "kube-apiserver", "--service-cluster-ip-range=\"fd02::/108,10.152.184.0/24\"\n")
	if v, err := PodCIDR(dir); v != "10.2.0.0/16" || err != nil {
		t.Errorf("IPv6-first dual-stack PodCIDR = %q, %v; want 10.2.0.0/16", v, err)
	}
	if v, err := ServiceCIDR(dir); v != "10.152.184.0/24" || err != nil {
		t.Errorf("IPv6-first dual-stack ServiceCIDR = %q, %v; want 10.152.184.0/24", v, err)
	}
}

func TestNodeNamePrecedence(t *testing.T) {
	dir := t.TempDir()
	hostname := func() (string, error) { return "HostName", nil }
	env := func(v string) func(string) string {
		return func(k string) string {
			if k == "NODE_NAME" {
				return v
			}
			return ""
		}
	}

	if n, _ := NodeName(env(""), dir, hostname); n != "hostname" {
		t.Errorf("hostname fallback = %q, want lower-cased hostname", n)
	}
	writeArgs(t, dir, "kubelet", "--hostname-override=from-args\n")
	if n, _ := NodeName(env(""), dir, hostname); n != "from-args" {
		t.Errorf("kubelet args = %q, want from-args", n)
	}
	if n, _ := NodeName(env("from-env"), dir, hostname); n != "from-env" {
		t.Errorf("NODE_NAME = %q, want from-env", n)
	}
	failing := func() (string, error) { return "", errors.New("boom") }
	if _, err := NodeName(env(""), t.TempDir(), failing); err == nil {
		t.Error("expected hostname error")
	}
}
