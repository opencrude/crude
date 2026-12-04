package session

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"

	"crude/agent/prompt"
	"crude/agent/sessiondb"
	"crude/agent/turnloop"
)

// Each root or child has its own session database. The generation fences this
// projection from a replacement context; it is not an alternate history.
type requestPrefix struct {
	Generation uint64
	Root       *rootSettingsEpoch
	Guidance   *turnloop.GuidanceEpoch
}

type rootSettingsEpoch struct {
	Base, Effective prompt.RootOptions
	BaseHash        [32]byte
	ResetUpdates    bool
}

func loadRequestPrefix(ctx context.Context, db *sql.DB, generation uint64) (requestPrefix, error) {
	raw, err := sessiondb.LoadRuntimeState(ctx, db, sessiondb.RequestPrefixKey)
	if err != nil || len(raw) == 0 {
		return requestPrefix{}, err
	}
	var saved requestPrefix
	if err := json.Unmarshal(raw, &saved); err != nil {
		return requestPrefix{}, fmt.Errorf("read saved request prefix: %w", err)
	}
	if saved.Generation != generation {
		return requestPrefix{}, nil
	}
	return saved, nil
}

func (p requestPrefix) update() (*sessiondb.RuntimeStateUpdate, error) {
	raw, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	return &sessiondb.RuntimeStateUpdate{Key: sessiondb.RequestPrefixKey, Value: raw}, nil
}

func (p requestPrefix) same(other requestPrefix) bool {
	if p.Generation != other.Generation || p.Guidance != other.Guidance {
		return false
	}
	if p.Root == nil || other.Root == nil {
		return p.Root == other.Root
	}
	return *p.Root == *other.Root
}

func (epoch rootPromptEpoch) saved(previous *rootSettingsEpoch) *rootSettingsEpoch {
	next := rootSettingsEpoch{Base: epoch.baseOptions, Effective: epoch.effectiveOptions, BaseHash: epoch.baseHash, ResetUpdates: epoch.resetUpdates}
	if previous != nil && *previous == next {
		return previous
	}
	return &next
}

func (p requestPrefix) rootEpoch() rootPromptEpoch {
	if p.Root == nil {
		return rootPromptEpoch{}
	}
	epoch := newRootPromptEpoch(p.Root.Base, p.Generation)
	// Re-render from shipped policy. A genuine change to the instructions
	// takes effect now; saved bytes cannot pin an obsolete system contract.
	if epoch.baseHash != p.Root.BaseHash {
		return rootPromptEpoch{}
	}
	epoch.effectiveOptions = p.Root.Effective
	epoch.effective = prompt.RootSections(p.Root.Effective)
	epoch.resetUpdates = p.Root.ResetUpdates
	return epoch
}

func (s *recoveryRunState) stageRequestPrefix(prefix requestPrefix, previous *requestPrefix) error {
	if prefix.same(*previous) {
		return nil
	}
	update, err := prefix.update()
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.requestPrefix = update
	s.mu.Unlock()
	*previous = prefix
	return nil
}
