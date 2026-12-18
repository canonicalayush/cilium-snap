// Package kube loads the kubeconfig that ciliumd uses to reach the API server.
package kube

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"time"

	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
)

// RetryInterval is how often Wait retries while the kubeconfig is unusable.
const RetryInterval = 30 * time.Second

// Load reads the kubeconfig at path.
func Load(path string) (*rest.Config, error) {
	return clientcmd.BuildConfigFromFlags("", path)
}

// Wait returns the kubeconfig at path, retrying every RetryInterval until it
// exists and loads. It returns ctx.Err() once ctx is done.
func Wait(ctx context.Context, log *slog.Logger, path string) (*rest.Config, error) {
	for {
		cfg, err := Load(path)
		if err == nil {
			return cfg, nil
		}
		if errors.Is(err, fs.ErrNotExist) {
			log.Info("kubeconfig not present, waiting", "path", path)
		} else {
			log.Error("cannot load kubeconfig", "path", path, "error", err)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(RetryInterval):
		}
	}
}
