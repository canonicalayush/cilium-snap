package gc

import (
	"context"
	"strconv"
	"strings"

	"github.com/canonical/cilium-snap/ciliumd/internal/ipam"
	"github.com/canonical/cilium-snap/ciliumd/internal/store"
)

const (
	identityBase = "cilium/state/identities/v1"
	masterPrefix = identityBase + "/id/"
	slavePrefix  = identityBase + "/value/"
	nodesPrefix  = "cilium/state/nodes/v1/"

	// Default cluster-0 identity range; nonzero cluster IDs shift by clusterID<<16.
	minIdentity = 256
	maxIdentity = 65535
)

func identityRange(clusterID uint32) (uint64, uint64) {
	base := uint64(clusterID) << 16
	min := base
	if min < minIdentity {
		min = minIdentity
	}
	return min, base | maxIdentity
}

// IdentityCandidates returns the identity masters without any slave key as
// key -> modification revision. A master identity/id/<n> holds the label
// string L; every node using it holds identity/value/L/<node-ip> = <n>.
func IdentityCandidates(ctx context.Context, s store.Store, clusterID uint32) (map[string]string, error) {
	slaves, err := s.List(ctx, slavePrefix)
	if err != nil {
		return nil, err
	}
	// Label strings contain '/', so a key with prefix value/L/ may belong to a
	// longer label string. Split at the last '/' to get the exact label string.
	inUse := map[[2]string]bool{}
	for _, kv := range slaves {
		rest := strings.TrimPrefix(kv.Key, slavePrefix)
		if i := strings.LastIndexByte(rest, '/'); i >= 0 {
			inUse[[2]string{rest[:i], kv.Value}] = true
		}
	}

	masters, err := s.List(ctx, masterPrefix)
	if err != nil {
		return nil, err
	}
	minID, maxID := identityRange(clusterID)
	candidates := map[string]string{}
	for _, kv := range masters {
		idStr := strings.TrimPrefix(kv.Key, masterPrefix)
		id, err := strconv.ParseUint(idStr, 10, 32)
		if err != nil || id < minID || id > maxID || inUse[[2]string{kv.Value, idStr}] {
			continue
		}
		candidates[kv.Key] = strconv.FormatInt(kv.ModRev, 10)
	}
	return candidates, nil
}

// deleteIfRev returns a Kind.Delete that deletes key if its modification
// revision is still the revision in token.
func deleteIfRev(s store.Store) func(ctx context.Context, key, token string) (bool, error) {
	return func(ctx context.Context, key, token string) (bool, error) {
		rev, err := strconv.ParseInt(token, 10, 64)
		if err != nil {
			return false, err
		}
		return s.DeleteIfRev(ctx, key, rev)
	}
}

// IdentityKind is the kvstore identity master GC. Masters are deleted without
// the allocator lock; cilium-agent re-creates a master that is deleted while
// in use.
func IdentityKind(s store.Store, clusterID uint32) Kind {
	return Kind{
		Name:       "identity",
		Candidates: func(ctx context.Context) (map[string]string, error) { return IdentityCandidates(ctx, s, clusterID) },
		Delete:     deleteIfRev(s),
	}
}

// nodeLive reports whether node is live in either the kvstore or k8sLive.
func nodeLive(ctx context.Context, s store.Store, node string, k8sLive func(node string) (bool, error)) (bool, error) {
	nodes, err := s.List(ctx, nodesPrefix)
	if err != nil {
		return false, err
	}
	for _, kv := range nodes {
		if kv.Key[strings.LastIndexByte(kv.Key, '/')+1:] == node {
			return true, nil
		}
	}
	if k8sLive != nil {
		return k8sLive(node)
	}
	return false, nil
}

// ClaimCandidates returns the IPAM claims of nodes that are gone, as
// key -> modification revision, never the claim of ownNode. A node is live
// if it has a node record in the kvstore or if k8sLive says so.
func ClaimCandidates(ctx context.Context, s store.Store, ownNode string, k8sLive func(node string) (bool, error)) (map[string]string, error) {
	claims, err := s.List(ctx, ipam.ClaimPrefix)
	if err != nil {
		return nil, err
	}
	nodes, err := s.List(ctx, nodesPrefix)
	if err != nil {
		return nil, err
	}
	registered := make(map[string]bool, len(nodes))
	for _, kv := range nodes {
		registered[kv.Key[strings.LastIndexByte(kv.Key, '/')+1:]] = true
	}

	candidates := map[string]string{}
	for _, kv := range claims {
		node := strings.TrimPrefix(kv.Key, ipam.ClaimPrefix)
		if node == ownNode || registered[node] {
			continue
		}
		if k8sLive != nil {
			live, err := k8sLive(node)
			if err != nil {
				return nil, err
			}
			if live {
				continue
			}
		}
		candidates[kv.Key] = strconv.FormatInt(kv.ModRev, 10)
	}
	return candidates, nil
}

// ClaimKind is the IPAM claim GC; see ClaimCandidates for k8sLive.
func ClaimKind(s store.Store, ownNode string, k8sLive func(node string) (bool, error)) Kind {
	return Kind{
		Name:       "claim",
		Candidates: func(ctx context.Context) (map[string]string, error) { return ClaimCandidates(ctx, s, ownNode, k8sLive) },
		Delete: func(ctx context.Context, key, token string) (bool, error) {
			rev, err := strconv.ParseInt(token, 10, 64)
			if err != nil {
				return false, err
			}
			lockCtx, unlock, err := s.Lock(ctx, ipam.LockName, lockTTL)
			if err != nil {
				return false, err
			}
			defer unlock()
			ctx = lockCtx
			live, err := nodeLive(ctx, s, strings.TrimPrefix(key, ipam.ClaimPrefix), k8sLive)
			if err != nil || live {
				return false, err
			}
			return s.DeleteIfRev(ctx, key, rev)
		},
	}
}
