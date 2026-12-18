package store

import (
	"context"
	"sort"
	"strings"
	"sync"
	"time"
)

// Fake is an in-memory Store for tests.
type Fake struct {
	mu    sync.Mutex
	rev   int64
	data  map[string]KV
	locks map[string]chan struct{}
}

var _ Store = (*Fake)(nil)

// NewFake returns an empty in-memory store.
func NewFake() *Fake {
	return &Fake{data: map[string]KV{}, locks: map[string]chan struct{}{}}
}

func (f *Fake) Get(_ context.Context, key string) (string, int64, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	kv, ok := f.data[key]
	return kv.Value, kv.ModRev, ok, nil
}

func (f *Fake) Put(_ context.Context, key, value string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rev++
	f.data[key] = KV{Key: key, Value: value, ModRev: f.rev}
	return nil
}

func (f *Fake) PutIfNotExists(_ context.Context, key, value string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.data[key]; ok {
		return false, nil
	}
	f.rev++
	f.data[key] = KV{Key: key, Value: value, ModRev: f.rev}
	return true, nil
}

func (f *Fake) Delete(_ context.Context, key string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.data[key]; ok {
		f.rev++
		delete(f.data, key)
	}
	return nil
}

func (f *Fake) DeleteIfRev(_ context.Context, key string, rev int64) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if kv, ok := f.data[key]; !ok || kv.ModRev != rev {
		return false, nil
	}
	f.rev++
	delete(f.data, key)
	return true, nil
}

func (f *Fake) List(_ context.Context, prefix string) ([]KV, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var kvs []KV
	for k, kv := range f.data {
		if strings.HasPrefix(k, prefix) {
			kvs = append(kvs, kv)
		}
	}
	sort.Slice(kvs, func(i, j int) bool { return kvs[i].Key < kvs[j].Key })
	return kvs, nil
}

// slot returns the one-element semaphore that backs the named mutex.
func (f *Fake) slot(name string) chan struct{} {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, ok := f.locks[name]
	if !ok {
		c = make(chan struct{}, 1)
		f.locks[name] = c
	}
	return c
}

func (f *Fake) Lock(ctx context.Context, name string, _ time.Duration) (context.Context, func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	c := f.slot(name)
	select {
	case c <- struct{}{}:
		lockCtx, cancel := context.WithCancel(ctx)
		var once sync.Once
		return lockCtx, func() {
			once.Do(func() {
				cancel()
				<-c
			})
		}, nil
	case <-ctx.Done():
		return nil, nil, ctx.Err()
	}
}

func (f *Fake) TryLock(ctx context.Context, name string, _ time.Duration) (context.Context, func(), bool, error) {
	c := f.slot(name)
	select {
	case c <- struct{}{}:
		lockCtx, cancel := context.WithCancel(ctx)
		var once sync.Once
		return lockCtx, func() {
			once.Do(func() {
				cancel()
				<-c
			})
		}, true, nil
	default:
		return nil, nil, false, nil
	}
}
