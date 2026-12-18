package policy

import (
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

var discard = slog.New(slog.DiscardHandler)

const goodCNP = `apiVersion: cilium.io/v2
kind: CiliumNetworkPolicy
metadata:
  name: allow-a
  namespace: default
spec:
  endpointSelector:
    matchLabels:
      app: b
  ingress:
  - fromEndpoints:
    - matchLabels:
        app: a
`

const goodCCNP = `apiVersion: cilium.io/v2
kind: CiliumClusterwideNetworkPolicy
metadata:
  name: allow-a
spec:
  endpointSelector:
    matchLabels:
      app: b
  ingress:
  - fromEndpoints:
    - matchLabels:
        app: a
`

func TestValidate(t *testing.T) {
	tests := []struct {
		name, file, data, wantErr string
	}{
		{"CNP", "p.yaml", goodCNP, ""},
		{"CCNP", "p.yaml", goodCCNP, ""},
		{"path is ignored", "/some/dir/p.yaml", goodCNP, ""},
		{"namespaceless CNP is clusterwide", "p.yaml", strings.Replace(goodCNP, "  namespace: default\n", "", 1), ""},
		{"wrong kind", "p.yaml", strings.Replace(goodCNP, "CiliumNetworkPolicy", "NetworkPolicy", 1), "unsupported kind"},
		{"missing kind", "p.yaml", strings.Replace(goodCNP, "kind: CiliumNetworkPolicy\n", "", 1), "unsupported kind"},
		{"bad extension", "p.yml", goodCNP, "must end in .yaml"},
		{"bad name", "Not_Valid.yaml", goodCNP, "DNS-1123"},
		{"YAML syntax error", "p.yaml", "kind: [unclosed\n", "invalid YAML"},
		{"wrong field type", "p.yaml", "kind: CiliumNetworkPolicy\nspec: 3\n", "invalid policy"},
		{"invalid rule", "p.yaml", "kind: CiliumNetworkPolicy\nmetadata:\n  name: x\n  namespace: d\nspec: {}\n", "invalid policy"},
		{"no spec", "p.yaml", "kind: CiliumNetworkPolicy\nmetadata:\n  name: x\n  namespace: d\n", "invalid policy"},
		{"null entry in specs", "p.yaml", "kind: CiliumNetworkPolicy\nmetadata:\n  name: x\n  namespace: d\nspecs:\n  - null\n", "specs[0] is null"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := Validate(discard, "default", tt.file, []byte(tt.data))
			switch {
			case tt.wantErr == "" && err != nil:
				t.Fatalf("unexpected error: %v", err)
			case tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)):
				t.Fatalf("err = %v, want substring %q", err, tt.wantErr)
			}
		})
	}
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestInstallRemoveList(t *testing.T) {
	dir, src := t.TempDir(), t.TempDir()
	good, bad := filepath.Join(src, "allow-a.yaml"), filepath.Join(src, "bad.yaml")
	write(t, good, goodCCNP)
	write(t, bad, "kind: [unclosed")

	if err := Install(discard, dir, "default", bad); err == nil {
		t.Fatal("invalid policy was installed")
	}
	if names, _ := List(dir); len(names) != 0 {
		t.Fatalf("directory not empty after rejected install: %v", names)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 0 {
		t.Fatalf("rejected install left files behind: %v", entries)
	}

	if err := Install(discard, dir, "default", good); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(filepath.Join(dir, "allow-a.yaml"))
	if string(got) != goodCCNP {
		t.Errorf("installed content differs")
	}
	// The only file the agent can see is the complete one; no temporary file remains.
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Fatalf("directory after install: %v", entries)
	}
	if names, _ := List(dir); !slices.Equal(names, []string{"allow-a.yaml"}) {
		t.Fatalf("List = %v", names)
	}

	if err := Remove(dir, "../allow-a"); err == nil {
		t.Error("path traversal accepted")
	}
	if err := Remove(dir, "allow-a"); err != nil {
		t.Fatal(err)
	}
	if names, _ := List(dir); len(names) != 0 {
		t.Fatalf("List after remove = %v", names)
	}
}

func TestInstallTempFileIsIgnoredByAgent(t *testing.T) {
	// The temporary name must not be loadable by the agent: not a .yaml file.
	if fileNameError(".tmp.12345") == nil {
		t.Fatal("temporary file name would be loaded by cilium-agent")
	}
}

func TestInstallConcurrent(t *testing.T) {
	dir, src := t.TempDir(), t.TempDir()
	good := filepath.Join(src, "allow-a.yaml")
	write(t, good, goodCCNP)

	const n = 8
	errs := make(chan error, n)
	var wg sync.WaitGroup
	for range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- Install(discard, dir, "default", good)
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent Install failed: %v", err)
		}
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 || entries[0].Name() != "allow-a.yaml" {
		t.Fatalf("directory after concurrent installs: %v", entries)
	}
}

func TestQuarantine(t *testing.T) {
	dir, rejected := t.TempDir(), filepath.Join(t.TempDir(), "rejected")
	write(t, filepath.Join(dir, "good.yaml"), goodCNP)
	write(t, filepath.Join(dir, "broken.yaml"), "kind: [unclosed")
	write(t, filepath.Join(dir, "wrong-kind.yaml"), "kind: Pod\n")
	write(t, filepath.Join(dir, "notes.txt"), "not a policy")
	write(t, filepath.Join(dir, "Bad_Name.yaml"), "kind: [unclosed") // ignored by the agent by name
	// Unreadable: the agent Fatals on it as much as on unparsable YAML.
	if err := os.Symlink(filepath.Join(dir, "missing-target"), filepath.Join(dir, "dangling.yaml")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "subdir.yaml"), 0o755); err != nil {
		t.Fatal(err)
	}

	moved, err := Quarantine(discard, dir, rejected, "default")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(moved, []string{"broken.yaml", "dangling.yaml", "subdir.yaml", "wrong-kind.yaml"}) {
		t.Fatalf("moved = %v", moved)
	}
	var left []string
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		left = append(left, e.Name())
	}
	if !slices.Equal(left, []string{"Bad_Name.yaml", "good.yaml", "notes.txt"}) {
		t.Fatalf("left in policies dir: %v", left)
	}
	for _, n := range moved {
		// Lstat: a moved dangling symlink has no target to follow.
		if _, err := os.Lstat(filepath.Join(rejected, n)); err != nil {
			t.Errorf("%s not in rejected dir: %v", n, err)
		}
	}

	if moved, err := Quarantine(discard, dir, rejected, "default"); err != nil || len(moved) != 0 {
		t.Fatalf("second run moved %v, err %v", moved, err)
	}

	// Re-quarantining over existing file/dir collisions in rejectedDir must succeed.
	if err := os.Mkdir(filepath.Join(dir, "broken.yaml"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "subdir.yaml"), []byte("not: [valid\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if moved, err := Quarantine(discard, dir, rejected, "default"); err != nil || !slices.Equal(moved, []string{"broken.yaml", "subdir.yaml"}) {
		t.Fatalf("collision run moved %v, err %v", moved, err)
	}
}
