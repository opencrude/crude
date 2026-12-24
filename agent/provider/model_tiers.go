package provider

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"sync"
	"time"
)

// ListedTiers describes one model in the authenticated Codex listing. A missing
// entry means unknown; a present entry with no offered tiers means Standard only.
type ListedTiers struct {
	Offered    []string
	Default    string
	Persistent bool `json:"persistent,omitempty"`
}

// TierRoster is a read-only projection of an account listing, keyed by model ID.
type TierRoster map[string]ListedTiers

// Clone detaches the roster from its owner.
func (r TierRoster) Clone() TierRoster {
	if r == nil {
		return nil
	}
	out := make(TierRoster, len(r))
	for id, t := range r {
		t.Offered = slices.Clone(t.Offered)
		out[id] = t
	}
	return out
}

// Native returns the native request tiers available for this model. Explicit
// Standard remains valid even when the model defaults to a premium tier.
func (t *ListedTiers) Native(native []string) []string {
	if t == nil {
		return native
	}
	out := make([]string, 0, len(native))
	for _, id := range native {
		if id == "default" || slices.Contains(t.Offered, id) {
			out = append(out, id)
		}
	}
	return out
}

// CachedTierRoster returns the core's public model-tier projection. The key
// includes the account, endpoint, wire and credential identity, never the label.
func CachedTierRoster(a Account) TierRoster {
	if a.Connection.StandardForModel("", a.ProviderID) != "codex" {
		return nil
	}
	p := &Provider{ID: a.ProviderID, BaseURL: a.Connection.ProviderURL, AccountID: a.ID, StandardName: "codex", compactionCredential: compactionCredential(a)}
	return activeTierStore().get(p.tierScope()).Clone()
}
func (p *Provider) tierScope() string {
	if p.ProtocolID() != "codex" || p.AccountID == "" {
		return ""
	}
	return p.ReplayScope() + ":" + p.AccountID + ":" + p.compactionCredential
}

type tierRecord struct {
	roster  TierRoster
	expires int64
}
type tierStore struct {
	records sync.Map
	writeMu sync.Mutex
	db      *sql.DB
}

var transientTiers tierStore

func activeTierStore() *tierStore {
	if c := activeModelCatalog.Load(); c != nil {
		return &c.tiers
	}
	return &transientTiers
}
func (s *tierStore) get(key string) TierRoster {
	if key != "" {
		if v, ok := s.records.Load(key); ok {
			record := v.(tierRecord)
			if record.expires > time.Now().Unix() {
				return record.roster
			}
		}
	}
	return nil
}
func (s *tierStore) load(db *sql.DB) error {
	s.db = db
	now := time.Now().Unix()
	if _, err := db.Exec(`DELETE FROM account_model_tiers WHERE expires<=?`, now); err != nil {
		return err
	}
	rows, err := db.Query(`SELECT scope, roster, expires FROM account_model_tiers`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var key string
		var raw []byte
		var r tierRecord
		if err := rows.Scan(&key, &raw, &r.expires); err != nil {
			return err
		}
		if err := json.Unmarshal(raw, &r.roster); err != nil {
			return err
		}
		s.records.Store(key, r)
	}
	return rows.Err()
}
func (s *tierStore) replace(ctx context.Context, key string, binding *accountBinding, models []ModelInfo) error {
	if key == "" {
		return nil
	}
	roster := TierRoster{}
	for _, model := range models {
		if model.TiersListed || model.Persistent {
			roster[model.ID] = ListedTiers{Offered: slices.Clone(model.ServiceTiers), Default: model.DefaultServiceTier, Persistent: model.Persistent}
		}
	}
	expires := time.Now().Add(24 * time.Hour).Unix()
	if err := binding.lockCurrent(); err != nil {
		return err
	}
	s.writeMu.Lock()
	binding.unlock()
	defer s.writeMu.Unlock()
	if s.db != nil {
		raw, err := json.Marshal(roster)
		if err != nil {
			return err
		}
		if _, err = s.db.ExecContext(ctx, `INSERT OR REPLACE INTO account_model_tiers(scope,roster,expires) VALUES (?,?,?)`, key, raw, expires); err != nil {
			return err
		}
	}
	s.records.Store(key, tierRecord{roster, expires})
	return nil
}
