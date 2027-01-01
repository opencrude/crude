package harness

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// bindingLifetime is how long a binding that no turn used stays on disk.
const bindingLifetime = 180 * 24 * time.Hour

// Binding connects one Crude agent of one Crude session to a session of an
// agent program. With it, the next turn resumes the agent's own session and
// sends only what the agent has not seen, instead of the whole transcript.
type Binding struct {
	Original *Original `json:"original,omitempty"`
	// Agent is the agent address, as provider.AgentAddress.String gives it.
	Agent string `json:"agent"`
	// Session is the agent's ACP session id.
	Session string `json:"session"`
	// Cwd is the folder that the agent session uses.
	Cwd string `json:"cwd"`
	// Synced is the InternalID of the last Crude message that the agent
	// session holds. The next prompt starts after it.
	Synced string `json:"synced,omitempty"`
	// Instructed reports that the agent session holds Crude's instructions
	// as a message. An agent that takes a system prompt gets them each time
	// it opens the session.
	Instructed bool `json:"instructed,omitempty"`
	// Imported marks a session that Crude imported from the agent's own
	// history, not one that Crude started.
	Imported bool `json:"imported,omitempty"`
	// Cost is the agent's cumulative session cost that Crude already
	// counted, in USD, so a resumed session does not count it twice.
	Cost      float64   `json:"cost,omitempty"`
	CostKnown bool      `json:"cost_known,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Bindings keeps bindings in one JSON file.
type Bindings struct {
	Path string

	mu      sync.Mutex
	loaded  bool
	loadErr error
	items   map[string]Binding
}

func bindingKey(crudeSession, crudeAgent, address string) string {
	return crudeSession + "\x00" + crudeAgent + "\x00" + address
}

func (b *Bindings) loadLocked() {
	if b.loaded {
		return
	}
	b.loaded = true
	b.items = make(map[string]Binding)
	if b.Path == "" {
		return
	}
	data, err := os.ReadFile(b.Path)
	if err != nil {
		if !os.IsNotExist(err) {
			b.loadErr = err
		}
		return
	}
	var file struct {
		Bindings map[string]Binding `json:"bindings"`
	}
	if err := json.Unmarshal(data, &file); err != nil {
		b.loadErr = err
		return
	}
	if file.Bindings != nil {
		b.items = file.Bindings
	}
}

func (b *Bindings) saveLocked() error {
	if b.loadErr != nil {
		return b.loadErr
	}
	if b.Path == "" {
		return nil
	}
	cutoff := time.Now().Add(-bindingLifetime)
	for key, binding := range b.items {
		if binding.Original == nil && binding.UpdatedAt.Before(cutoff) {
			delete(b.items, key)
		}
	}
	data, err := json.MarshalIndent(struct {
		Bindings map[string]Binding `json:"bindings"`
	}{b.items}, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(b.Path), 0o700); err != nil {
		return err
	}
	return writeFileAtomic(b.Path, data, 0o600)
}

// Get returns the binding of a Crude agent to an agent address.
func (b *Bindings) Get(crudeSession, crudeAgent, address string) (Binding, bool) {
	if b == nil {
		return Binding{}, false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.loadLocked()
	binding, ok := b.items[bindingKey(crudeSession, crudeAgent, address)]
	return cloneBinding(binding), ok
}

// Put stores a binding.
func (b *Bindings) Put(crudeSession, crudeAgent string, binding Binding) error {
	if b == nil {
		return nil
	}
	if binding.Agent == "" || binding.Session == "" {
		return errors.New("a binding needs an agent and a session")
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.loadLocked()
	for key, item := range b.items {
		owner, _, _ := strings.Cut(key, "\x00")
		if item.Original != nil && item.Agent == binding.Agent && (item.Session == binding.Session || owner == crudeSession && crudeAgent == "") {
			return errOriginal
		}
	}
	binding.UpdatedAt = time.Now().UTC()
	b.items[bindingKey(crudeSession, crudeAgent, binding.Agent)] = binding
	return b.saveLocked()
}

// FindSession returns the Crude session that holds the given session of an
// agent program, the most recently used one when there are more.
func (b *Bindings) FindSession(address, agentSession string) (string, bool) {
	if b == nil || address == "" || agentSession == "" {
		return "", false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.loadLocked()
	var found string
	var at time.Time
	for key, binding := range b.items {
		if binding.Agent != address || binding.Session != agentSession {
			continue
		}
		crudeSession, _, _ := strings.Cut(key, "\x00")
		if found == "" || binding.UpdatedAt.After(at) {
			found, at = crudeSession, binding.UpdatedAt
		}
	}
	return found, found != ""
}

// Started maps each session that Crude opened in an agent program, by the
// program's own ID, to the Crude session that holds it. A session that Crude
// continues from the program's own history is not among them.
func (b *Bindings) Started() map[string]string {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.loadLocked()
	started := make(map[string]string, len(b.items))
	for key, binding := range b.items {
		if binding.Original == nil && !binding.Imported {
			started[binding.Session], _, _ = strings.Cut(key, "\x00")
		}
	}
	return started
}

// Delete removes a binding.
func (b *Bindings) Delete(crudeSession, crudeAgent, address string) error {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.loadLocked()
	delete(b.items, bindingKey(crudeSession, crudeAgent, address))
	return b.saveLocked()
}

// DeleteSession removes every binding of a Crude session.
func (b *Bindings) DeleteSession(crudeSession string) error {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.loadLocked()
	prefix := crudeSession + "\x00"
	changed := false
	for key := range b.items {
		if len(key) >= len(prefix) && key[:len(prefix)] == prefix {
			delete(b.items, key)
			changed = true
		}
	}
	if !changed {
		return nil
	}
	return b.saveLocked()
}
