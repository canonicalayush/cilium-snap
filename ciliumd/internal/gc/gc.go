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
	"strconv"
	"strings"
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

// parseMark splits a stored mark into its token and mark timestamp. Plain-token
// marks without a timestamp are accepted with hasTime == false.
func parseMark(val string) (token string, markedAt time.Time, hasTime bool) {
	tok, ts, ok := strings.Cut(val, "\n")
	if !ok {
		return val, time.Time{}, false
	}
	ns, err := strconv.ParseInt(ts, 10, 64)
	if err != nil {
		return val, time.Time{}, false
	}
	return tok, time.Unix(0, ns), true
}

// Sweep applies the two-round rule to one kind: a candidate is deleted when
// the previous round marked it with the same token and at least minAge has
// elapsed since it was marked, otherwise it is marked. Marks of keys that are
// no longer candidates are dropped.
func Sweep(ctx context.Context, s store.Store, kind string, candidates map[string]string, minAge time.Duration, del func(key, token string) (bool, error)) (deleted []string, err error) {
	prefix := MarkPrefix + kind + "/"
	marks, err := s.List(ctx, prefix)
	if err != nil {
		return nil, err
	}
	now := time.Now()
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
		prev, ok := previous[key]
		prevToken, markedAt, hasTime := parseMark(prev)
		if !ok || prevToken != token {
			errs = append(errs, s.Put(ctx, prefix+key, token+"\n"+strconv.FormatInt(now.UnixNano(), 10)))
			continue
		}
		if minAge > 0 && hasTime && now.Sub(markedAt) < minAge {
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
func Once(ctx context.Context, log *slog.Logger, s store.Store, minAge time.Duration, kinds []Kind) error {
	lockCtx, unlock, ok, err := s.TryLock(ctx, GCLockName, lockTTL)
	if err != nil {
		return err
	}
	if !ok {
		log.Info("another node is running garbage collection")
		return nil
	}
	defer unlock()
	ctx = lockCtx

	var errs []error
	for _, k := range kinds {
		candidates, err := k.Candidates(ctx)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", k.Name, err))
			continue
		}
		deleted, err := Sweep(ctx, s, k.Name, candidates, minAge, func(key, token string) (bool, error) {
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
func Run(ctx context.Context, log *slog.Logger, s store.Store, interval time.Duration, kinds func(context.Context) ([]Kind, error)) {
	timer := time.NewTimer(interval)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		roundCtx, cancel := context.WithTimeout(ctx, lockTTL)
		ks, err := kinds(roundCtx)
		if err == nil {
			err = Once(roundCtx, log, s, interval, ks)
		}
		cancel()
		if err != nil {
			log.Error("garbage collection failed", "error", err)
		}
		timer.Reset(interval)
	}
}
