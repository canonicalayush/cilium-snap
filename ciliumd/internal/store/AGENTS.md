# Store (`internal/store/`)

## Overview
Key-value interface over the cilium etcd, with an etcd implementation and an in-memory fake.

## Responsibilities
- `Store`: get/put/delete, revision-guarded delete, prefix list, blocking and non-blocking mutexes (etcd `concurrency` sessions).
- `NewEtcd` connects to the plaintext etcd of the snap; `Fake` backs unit tests of other packages.

## Key Files & Directories
- `store.go`: interface and `KV`.
- `etcd.go`: etcd implementation.
- `fake.go`: in-memory implementation.
