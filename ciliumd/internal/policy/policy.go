// Package policy validates and installs the static policy files that
// cilium-agent loads from its --static-cnp-path directory. The agent exits on
// a file it cannot parse, so files are checked before the agent sees them.
package policy

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"k8s.io/apimachinery/pkg/util/validation"
	"sigs.k8s.io/yaml"

	ciliumv2 "github.com/cilium/cilium/pkg/k8s/apis/cilium.io/v2"
)

const ext = ".yaml"

// fileNameError reports why cilium-agent would ignore a file with this name.
func fileNameError(name string) error {
	if filepath.Ext(name) != ext {
		return fmt.Errorf("file name %q must end in %s", name, ext)
	}
	if reasons := validation.IsDNS1123Subdomain(name); len(reasons) > 0 {
		return fmt.Errorf("file name %q is not a DNS-1123 subdomain: %s", name, strings.Join(reasons, "; "))
	}
	return nil
}

// Validate checks that data, stored as filename, is a policy cilium-agent
// accepts: a CiliumNetworkPolicy or CiliumClusterwideNetworkPolicy that parses
// into rules. A namespaceless CiliumNetworkPolicy is treated as clusterwide,
// as the agent does.
func Validate(logger *slog.Logger, clusterName, filename string, data []byte) error {
	if err := fileNameError(filepath.Base(filename)); err != nil {
		return err
	}
	jsonData, err := yaml.YAMLToJSON(data)
	if err != nil {
		return fmt.Errorf("invalid YAML: %w", err)
	}
	var cnp ciliumv2.CiliumNetworkPolicy
	if err := json.Unmarshal(jsonData, &cnp); err != nil {
		return fmt.Errorf("invalid policy: %w", err)
	}
	switch cnp.Kind {
	case "CiliumNetworkPolicy", "CiliumClusterwideNetworkPolicy":
	default:
		return fmt.Errorf("unsupported kind %q: want CiliumNetworkPolicy or CiliumClusterwideNetworkPolicy", cnp.Kind)
	}
	for i, rule := range cnp.Specs {
		if rule == nil {
			return fmt.Errorf("invalid policy: specs[%d] is null", i)
		}
	}
	if _, err := cnp.Parse(logger, clusterName); err != nil {
		return fmt.Errorf("invalid policy: %w", err)
	}
	return nil
}

// Install validates the file src and copies it into dir under its base name.
// The file appears in dir atomically: it is written under a name the agent
// ignores and renamed into place.
func Install(logger *slog.Logger, dir, clusterName, src string) error {
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	name := filepath.Base(src)
	if err := Validate(logger, clusterName, name, data); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	// The temp name must not end in .yaml (the agent would load it) and must
	// not embed the policy name: DNS-1123 names reach 253 chars and would
	// overflow NAME_MAX with a suffix attached.
	f, err := os.CreateTemp(dir, ".tmp.*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Chmod(0o644); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	// The rename must not outrun the data: a crash after it would leave the
	// agent a truncated policy file to Fatal on.
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, filepath.Join(dir, name)); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// Remove deletes the policy <name>.yaml from dir; name may include the extension.
func Remove(dir, name string) error {
	name = strings.TrimSuffix(name, ext)
	if name == "" || filepath.Base(name) != name {
		return fmt.Errorf("invalid policy name %q", name)
	}
	return os.Remove(filepath.Join(dir, name+ext))
}

// List returns the base names of the policy files in dir, sorted.
func List(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() && filepath.Ext(e.Name()) == ext {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	return names, nil
}

// Quarantine moves the files in dir that cilium-agent would load but fail
// Validate into rejectedDir, and returns their names. Files the agent ignores
// by name are left alone.
func Quarantine(logger *slog.Logger, dir, rejectedDir, clusterName string) (moved []string, err error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(rejectedDir, 0o755); err != nil {
		return nil, err
	}
	var errs []error
	for _, e := range entries {
		name := e.Name()
		if fileNameError(name) != nil {
			continue
		}
		path := filepath.Join(dir, name)
		data, err := os.ReadFile(path)
		if err != nil {
			// The agent Fatals on any name-valid .yaml it cannot read, including
			// broken symlinks, bad permissions, or .yaml-named subdirectories.
			if rerr := quarantineMove(path, filepath.Join(rejectedDir, name)); rerr != nil {
				errs = append(errs, rerr)
				continue
			}
			logger.Error("rejected unreadable policy file", "file", path, "moved-to", rejectedDir, "error", err)
			moved = append(moved, name)
			continue
		}
		verr := Validate(logger, clusterName, name, data)
		if verr == nil {
			continue
		}
		if err := quarantineMove(path, filepath.Join(rejectedDir, name)); err != nil {
			errs = append(errs, err)
			continue
		}
		logger.Error("rejected invalid policy file", "file", path, "moved-to", rejectedDir, "error", verr)
		moved = append(moved, name)
	}
	return moved, errors.Join(errs...)
}

func quarantineMove(src, dst string) error {
	if err := os.RemoveAll(dst); err != nil {
		return err
	}
	return os.Rename(src, dst)
}
