// Package store is the key-value interface ciliumd uses for cluster-wide state.
package store

import (
	"context"
	"time"
)

// KV is a key with its value and the etcd revision of its last modification.
type KV struct {
	Key, Value string
	ModRev     int64
}

// Store is a key-value store with revision-guarded deletes and mutexes.
type Store interface {
	// Get returns the value and modification revision of key.
	Get(ctx context.Context, key string) (value string, modRev int64, found bool, err error)
	Put(ctx context.Context, key, value string) error
	// PutIfNotExists creates key with value only if key does not exist yet,
	// reporting whether it did.
	PutIfNotExists(ctx context.Context, key, value string) (created bool, err error)
	Delete(ctx context.Context, key string) error
	// DeleteIfRev deletes key only if its modification revision is rev.
	DeleteIfRev(ctx context.Context, key string, rev int64) (deleted bool, err error)
	// List returns all keys with the given prefix, sorted by key.
	List(ctx context.Context, prefix string) ([]KV, error)
	// Lock blocks until the named mutex is held. lockCtx is cancelled if the
	// underlying lease expires before unlock is called.
	Lock(ctx context.Context, name string, ttl time.Duration) (lockCtx context.Context, unlock func(), err error)
	// TryLock acquires the named mutex without blocking; ok is false if it is held.
	TryLock(ctx context.Context, name string, ttl time.Duration) (lockCtx context.Context, unlock func(), ok bool, err error)
}
