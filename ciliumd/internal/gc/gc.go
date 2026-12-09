// Package gc removes state that nothing cleans up: identity masters in the
// kvstore, node IPAM claims and CiliumNode objects of nodes that are gone.
// Without cilium-operator this is ciliumd's job.
package gc

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"time"

	"github.com/canonical/cilium-snap/ciliumd/internal/store"
)

const (
	MarkPrefix = "cilium-snap/gc/marks/"
	GCLockName = "cilium-snap/gc/lock"

	lockTTL = 60 * time.Second
)

// Kind is one class of garbage.
type Kind struct {
	Name string
	// Candidates returns the garbage candidates as key -> version token. A
	// candidate is deleted once it is found unchanged in two rounds.
	Candidates func(ctx context.Context) (map[string]string, error)
	// Delete deletes the candidate if its version is still token and reports
	// whether it did.
	Delete func(ctx context.Context, key, token string) (bool, error)
}

// Sweep applies the two-round rule to one kind: a candidate is deleted when
// the previous round marked it with the same token, otherwise it is marked.
// Marks of keys that are no longer candidates are dropped.
func Sweep(ctx context.Context, s store.Store, kind string, candidates map[string]string, del func(key, token string) (bool, error)) (deleted []string, err error) {
	prefix := MarkPrefix + kind + "/"
	marks, err := s.List(ctx, prefix)
	if err != nil {
		return nil, err
	}
	previous := make(map[string]string, len(marks))
	for _, m := range marks {
		previous[m.Key[len(prefix):]] = m.Value
	}

	var errs []error
	for key := range previous {
		if _, ok := candidates[key]; !ok {
			errs = append(errs, s.Delete(ctx, prefix+key))
		}
	}

	keys := make([]string, 0, len(candidates))
	for key := range candidates {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		token := candidates[key]
		if prev, ok := previous[key]; !ok || prev != token {
			errs = append(errs, s.Put(ctx, prefix+key, token))
			continue
		}
		ok, err := del(key, token)
		if err != nil {
			errs = append(errs, fmt.Errorf("delete %s: %w", key, err))
			continue
		}
		if ok {
			deleted = append(deleted, key)
		}
		errs = append(errs, s.Delete(ctx, prefix+key))
	}
	return deleted, errors.Join(errs...)
}

// Once runs one GC round for all kinds under the cluster-wide GC lock. It does
// nothing if another node holds the lock.
func Once(ctx context.Context, log *slog.Logger, s store.Store, kinds []Kind) error {
	unlock, ok, err := s.TryLock(ctx, GCLockName, lockTTL)
	if err != nil {
		return err
	}
	if !ok {
		log.Info("another node is running garbage collection")
		return nil
	}
	defer unlock()

	var errs []error
	for _, k := range kinds {
		candidates, err := k.Candidates(ctx)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", k.Name, err))
			continue
		}
		deleted, err := Sweep(ctx, s, k.Name, candidates, func(key, token string) (bool, error) {
			return k.Delete(ctx, key, token)
		})
		for _, key := range deleted {
			log.Info("garbage collected", "kind", k.Name, "key", key)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", k.Name, err))
		}
	}
	return errors.Join(errs...)
}

// Run runs a GC round every interval until ctx is done. kinds is evaluated for
// each round; a failing round is logged and retried at the next tick.
func Run(ctx context.Context, log *slog.Logger, s store.Store, interval time.Duration, kinds func() ([]Kind, error)) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		ks, err := kinds()
		if err == nil {
			err = Once(ctx, log, s, ks)
		}
		if err != nil {
			log.Error("garbage collection failed", "error", err)
		}
	}
}
