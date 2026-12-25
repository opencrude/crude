package mcphost

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"crude/agent/mcptools"
)

// store keeps what the host must know after a restart: the session that
// each MCP client drives, and each account's last tool list, so that a
// client that connects again continues its session and sees its tools at
// once.
type store struct {
	path string

	mu   sync.Mutex
	data storeData
}

type storeData struct {
	Version  int                      `json:"version"`
	Accounts map[string]storedAccount `json:"accounts,omitempty"`
	// Secret signs the client IDs that the sign-in server gives to apps.
	Secret []byte `json:"secret,omitempty"`
}

type storedAccount struct {
	Tools []mcptools.Tool `json:"tools,omitempty"`
	// Environment is what the agent's system prompt said last about the
	// computer.
	Environment string                  `json:"environment,omitempty"`
	Clients     map[string]storedClient `json:"clients,omitempty"`
	// Revoked are the sign-ins that an app ended.
	Revoked []string `json:"revoked,omitempty"`
}

type storedClient struct {
	Session string `json:"session"`
	Folder  string `json:"folder"`
	// AnswerLimit is how long the client waits for an answer, when it showed
	// a limit.
	AnswerLimit time.Duration `json:"answer_limit,omitempty"`
}

const storeVersion = 1

func openStore(path string) *store {
	s := &store{path: path, data: storeData{Version: storeVersion}}
	if path == "" {
		return s
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return s
	}
	var data storeData
	if json.Unmarshal(raw, &data) == nil && data.Version == storeVersion {
		s.data = data
	}
	return s
}

func (s *store) secret() []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.data.Secret) == 0 {
		s.data.Secret = make([]byte, 32)
		_, _ = rand.Read(s.data.Secret)
		s.saveLocked()
	}
	return s.data.Secret
}

func (s *store) account(id string) storedAccount {
	s.mu.Lock()
	defer s.mu.Unlock()
	account := s.data.Accounts[id]
	out := storedAccount{Tools: slices.Clone(account.Tools), Environment: account.Environment, Revoked: slices.Clone(account.Revoked), Clients: map[string]storedClient{}}
	maps.Copy(out.Clients, account.Clients)
	return out
}

func (s *store) update(id string, change func(*storedAccount)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.data.Accounts == nil {
		s.data.Accounts = map[string]storedAccount{}
	}
	account := s.data.Accounts[id]
	change(&account)
	s.data.Accounts[id] = account
	s.saveLocked()
}

// keep drops the accounts that are not in ids.
func (s *store) keep(ids map[string]bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	changed := false
	for id := range s.data.Accounts {
		if !ids[id] {
			delete(s.data.Accounts, id)
			changed = true
		}
	}
	if changed {
		s.saveLocked()
	}
}

func (s *store) saveLocked() {
	if s.path == "" {
		return
	}
	raw, err := json.MarshalIndent(s.data, "", "  ")
	if err != nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return
	}
	temp := s.path + ".tmp"
	if err := os.WriteFile(temp, raw, 0o600); err != nil {
		return
	}
	if err := os.Rename(temp, s.path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		_ = os.Remove(temp)
	}
}
