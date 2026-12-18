package store

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	clientv3 "go.etcd.io/etcd/client/v3"
	"go.etcd.io/etcd/client/v3/concurrency"
	"go.uber.org/zap"
)

type etcd struct {
	cli *clientv3.Client
}

// NewEtcd connects to the etcd server at endpoint (host:port or URL).
func NewEtcd(endpoint string) (Store, error) {
	cli, err := clientv3.New(clientv3.Config{
		Endpoints:   []string{endpoint},
		DialTimeout: 5 * time.Second,
		// clientv3 dials lazily: without this a long-lived daemon client
		// never notices a silently dropped connection until the next RPC.
		DialKeepAliveTime:    30 * time.Second,
		DialKeepAliveTimeout: 10 * time.Second,
		PermitWithoutStream:  true,
		// Errors are returned to the caller; the client's own retry warnings
		// would only interleave JSON with the CLI output.
		Logger: zap.NewNop(),
	})
	if err != nil {
		return nil, fmt.Errorf("connect to etcd %s: %w", endpoint, err)
	}
	// The dial is non-blocking, so verify the server is actually reachable
	// now: callers get a connect error here, not at the first KV operation.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := cli.Status(ctx, endpoint); err != nil {
		_ = cli.Close()
		return nil, fmt.Errorf("connect to etcd %s: %w", endpoint, err)
	}
	return &etcd{cli: cli}, nil
}

func (e *etcd) Get(ctx context.Context, key string) (string, int64, bool, error) {
	resp, err := e.cli.Get(ctx, key)
	if err != nil {
		return "", 0, false, err
	}
	if len(resp.Kvs) == 0 {
		return "", 0, false, nil
	}
	kv := resp.Kvs[0]
	return string(kv.Value), kv.ModRevision, true, nil
}

func (e *etcd) Put(ctx context.Context, key, value string) error {
	_, err := e.cli.Put(ctx, key, value)
	return err
}

func (e *etcd) PutIfNotExists(ctx context.Context, key, value string) (bool, error) {
	resp, err := e.cli.Txn(ctx).
		If(clientv3.Compare(clientv3.ModRevision(key), "=", 0)).
		Then(clientv3.OpPut(key, value)).
		Commit()
	if err != nil {
		return false, err
	}
	return resp.Succeeded, nil
}

func (e *etcd) Delete(ctx context.Context, key string) error {
	_, err := e.cli.Delete(ctx, key)
	return err
}

func (e *etcd) DeleteIfRev(ctx context.Context, key string, rev int64) (bool, error) {
	if rev <= 0 {
		return false, nil
	}
	resp, err := e.cli.Txn(ctx).
		If(clientv3.Compare(clientv3.ModRevision(key), "=", rev)).
		Then(clientv3.OpDelete(key)).
		Commit()
	if err != nil {
		return false, err
	}
	return resp.Succeeded, nil
}

func (e *etcd) List(ctx context.Context, prefix string) ([]KV, error) {
	resp, err := e.cli.Get(ctx, prefix, clientv3.WithPrefix(), clientv3.WithSort(clientv3.SortByKey, clientv3.SortAscend))
	if err != nil {
		return nil, err
	}
	kvs := make([]KV, len(resp.Kvs))
	for i, kv := range resp.Kvs {
		kvs[i] = KV{Key: string(kv.Key), Value: string(kv.Value), ModRev: kv.ModRevision}
	}
	return kvs, nil
}

func (e *etcd) Lock(ctx context.Context, name string, ttl time.Duration) (context.Context, func(), error) {
	return e.lock(ctx, name, ttl, func(m *concurrency.Mutex) error { return m.Lock(ctx) })
}

func (e *etcd) TryLock(ctx context.Context, name string, ttl time.Duration) (context.Context, func(), bool, error) {
	lockCtx, unlock, err := e.lock(ctx, name, ttl, func(m *concurrency.Mutex) error { return m.TryLock(ctx) })
	if errors.Is(err, concurrency.ErrLocked) {
		return nil, nil, false, nil
	}
	if err != nil {
		return nil, nil, false, err
	}
	return lockCtx, unlock, true, nil
}

func (e *etcd) lock(ctx context.Context, name string, ttl time.Duration, acquire func(*concurrency.Mutex) error) (context.Context, func(), error) {
	ttlSec := int((ttl + time.Second - 1) / time.Second)
	if ttlSec < 1 {
		ttlSec = 1
	}
	session, err := concurrency.NewSession(e.cli, concurrency.WithTTL(ttlSec), concurrency.WithContext(ctx))
	if err != nil {
		return nil, nil, err
	}
	revoke := func() {
		// session.Close uses ctx, which may already be cancelled; orphan and
		// revoke with a fresh bounded context so the lease does not linger.
		session.Orphan()
		uctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = e.cli.Revoke(uctx, session.Lease())
	}
	m := concurrency.NewMutex(session, name)
	if err := acquire(m); err != nil {
		revoke()
		return nil, nil, err
	}
	lockCtx, cancelLock := context.WithCancel(ctx)
	go func() {
		select {
		case <-session.Done():
			cancelLock()
		case <-lockCtx.Done():
		}
	}()
	var once sync.Once
	return lockCtx, func() {
		once.Do(func() {
			cancelLock()
			uctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = m.Unlock(uctx)
			revoke()
		})
	}, nil
}
