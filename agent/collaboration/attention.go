package collaboration

import (
	"context"
	"strings"
)

// The runtime owns this namespace. Neither a peer's message body nor its
// chosen idempotency key can turn a peer request into background work.
const attentionPredicate = `(e.origin='runtime' AND e.kind='peer_note' AND e.idempotency_key GLOB 'attention:*')`

type attentionPolicy struct {
	store      *Store
	generation uint64
	enabled    bool
}

func (p *attentionPolicy) current() bool { return p.enabled && p.store.attention.Load() == p }

// SetAttention installs the workspace's current investigation admission.
// A masked row stays pending. It cannot block an explicit message behind it.
func (store *Store) SetAttention(generation uint64, enabled bool) {
	if store == nil {
		return
	}
	prior := store.attention.Load()
	if prior != nil && prior.generation == generation && prior.enabled == enabled {
		return
	}
	next := &attentionPolicy{store: store, generation: generation, enabled: enabled}
	store.attention.Store(next)
	if enabled && prior != nil {
		store.signal()
	}
}

// PublishAttention rechecks unsolicited work inside the journal transaction,
// including after waiting for an earlier writer or retrying a busy database.
func (store *Store) PublishAttention(ctx context.Context, generation uint64, r PublishRequest) (PublishResult, error) {
	p := store.attention.Load()
	if p == nil || !p.enabled || p.generation != generation {
		return PublishResult{}, context.Canceled
	}
	if r.Origin != OriginRuntime || r.Kind != EventPeerNote || !strings.HasPrefix(r.IdempotencyKey, "attention:") {
		return PublishResult{}, ErrInvalid
	}
	return store.publish(ctx, r, p)
}

// DispatchAllowed checks only automatic attention reservations. All other
// deliveries retain their existing admission and recovery rules.
func (d PendingDelivery) DispatchAllowed() bool { return d.attention == nil || d.attention.current() }
