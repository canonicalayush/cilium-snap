package kube

import (
	"errors"
	"io/fs"
	"path/filepath"
	"testing"
)

func TestLoadMissingFileIsNotExist(t *testing.T) {
	_, err := Load(filepath.Join(t.TempDir(), "missing.conf"))
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("err = %v; Wait relies on it matching fs.ErrNotExist", err)
	}
}
