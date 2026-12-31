package harness

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"crude/agent/provider"
	"crude/agent/sessionimport"
	"crude/agent/turnloop"
	acp "github.com/coder/acp-go-sdk"
)

// ProgramHomes derives store associations from the saved program, not the
// marketing name, credentials or model account.
func ProgramHomes(c *sessionimport.Catalog, id string, addr provider.AgentAddress) []sessionimport.AccountHome {
	var homes []sessionimport.AccountHome
	for _, src := range c.Sources {
		home := sessionimport.AccountHome{Source: src.ID, Program: sessionimport.Program{AccountID: id, Load: "unknown", Resume: "unknown"}}
		if addr.Registry != "" {
			if !slices.Contains(src.Agents, addr.Registry) {
				continue
			}
		} else {
			// A user command can identify a store with a literal program-specific
			// override. Never carry the environment, command or arguments into rows.
			for _, spec := range src.Readers {
				for _, pattern := range spec.Roots["all"] {
					if !strings.HasPrefix(pattern, "$") {
						continue
					}
					name, _, _ := strings.Cut(pattern[1:], "/")
					if strings.HasPrefix(name, "XDG_") {
						continue
					}
					value := addr.Env[name]
					if filepath.IsAbs(value) && !strings.Contains(value, "{{") {
						home.Variable, home.Directory = name, value
					}
				}
			}
			if home.Variable == "" {
				continue
			}
		}
		homes = append(homes, home)
	}
	return homes
}

// Original is a durable lease and delivery watermark for one imported chat.
// No environment values, program arguments or transcript bytes are saved here.
type Original struct {
	Source, Store, Locator, AccountID, Digest string
	Pending                                   bool
}

var errOriginal = errors.New("the original session is unavailable or has changed")

// VerifyOriginal compares the complete program record with its last acknowledged
// revision. It never trusts a home supplied by the shell or starts a process.
func VerifyOriginal(ctx context.Context, b Binding, p *provider.Provider) (string, error) {
	record, err := readOriginal(ctx, b, p)
	if err != nil {
		return "", err
	}
	return recordDigest(record)
}

func readOriginal(ctx context.Context, b Binding, p *provider.Provider) (*sessionimport.Session, error) {
	o := b.Original
	if o == nil || p.AccountID != o.AccountID || o.Pending {
		return nil, errOriginal
	}
	addr, err := p.AgentAddress()
	if err != nil || addr.ID() != b.Agent {
		return nil, errOriginal
	}
	c := sessionimport.NewCatalog(sessionimport.HostEnvironment())
	c.Accounts = ProgramHomes(c, p.AccountID, addr)
	record, err := c.Original(ctx, sessionimport.Entry{Source: o.Source, Store: o.Store, ID: b.Session, Locator: o.Locator}, o.AccountID)
	if err != nil {
		return nil, err
	}
	if !sessionimport.SameFolder(record.Workspace, b.Cwd) {
		return nil, errOriginal
	}
	return record, nil
}

func recordDigest(v any) (string, error) {
	data, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

// Keep only a digest while the program runs. A rewrite or truncation of
// earlier turns during the prompt must not become the next trusted baseline.
type sourcePrefix struct {
	count  int
	digest string
}

func verifyPrefix(record *sessionimport.Session, prior sourcePrefix) error {
	if len(record.Messages) < prior.count {
		return errOriginal
	}
	digest, err := recordDigest(record.Messages[:prior.count])
	if err != nil || digest != prior.digest {
		return errOriginal
	}
	return nil
}

func cloneBinding(b Binding) Binding {
	if b.Original != nil {
		copy := *b.Original
		b.Original = &copy
	}
	return b
}

// ClaimOriginal installs or resumes the same lease before the settings switch.
// A legacy link has no store proof; treat it as conflicting, never steal it.
func (b *Bindings) ClaimOriginal(owner string, binding Binding) (func() error, error) {
	if binding.Original == nil || binding.Original.Store == "" || binding.Agent == "" || binding.Session == "" || binding.Synced == "" || owner == "" {
		return nil, errOriginal
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.loadLocked()
	if b.loadErr != nil {
		return nil, b.loadErr
	}
	key := bindingKey(owner, "", binding.Agent)
	for k, item := range b.items {
		if k == key {
			continue
		}
		other, _, _ := strings.Cut(k, "\x00")
		if other == owner && (item.Original != nil || item.Agent == binding.Agent) {
			return nil, errOriginal
		}
		if item.Session != binding.Session {
			continue
		}
		if item.Original != nil && item.Original.Store == binding.Original.Store || item.Original == nil && item.Agent == binding.Agent {
			return nil, errOriginal
		}
	}
	if old, ok := b.items[key]; ok {
		if old.Original == nil || old.Original.Pending || *old.Original != *binding.Original || old.Session != binding.Session || old.Synced != binding.Synced || old.Cwd != binding.Cwd {
			return nil, errOriginal
		}
		return func() error { return nil }, nil
	}
	binding.UpdatedAt = time.Now().UTC()
	b.items[key] = cloneBinding(binding)
	if err := b.saveLocked(); err != nil {
		delete(b.items, key)
		return nil, err
	}
	return func() error {
		b.mu.Lock()
		defer b.mu.Unlock()
		if b.items[key].UpdatedAt != binding.UpdatedAt {
			return errOriginal
		}
		delete(b.items, key)
		return b.saveLocked()
	}, nil
}

// advanceOriginal is a compare-and-swap. A crash or uncertain prompt keeps
// Pending on disk. A future attempt must not repeat it or start a new one.
func (b *Bindings) advanceOriginal(owner string, prior Binding, next Binding) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.loadLocked()
	key := bindingKey(owner, "", prior.Agent)
	old, ok := b.items[key]
	if !ok || old.Original == nil || old.UpdatedAt != prior.UpdatedAt || old.Synced != prior.Synced || old.Original.Pending != prior.Original.Pending {
		return errOriginal
	}
	b.items[key] = cloneBinding(next)
	if err := b.saveLocked(); err != nil {
		b.items[key] = old
		return err
	}
	return nil
}

// A strict continuation cannot replace existing attachments with notes or
// silently reinterpret a prior user message as today's input.
func verifyMissed(messages []provider.ChatMessage, from int, caps acp.PromptCapabilities) error {
	if from < 0 || from >= len(messages) {
		return errOriginal
	}
	start := len(messages)
	for start > from && turnloop.ExternalPromptOrigin(messages[start-1]) {
		start--
	}
	for _, m := range messages[from:start] {
		for _, part := range m.Content.Parts() {
			if part.ImageURL == nil && len(part.Data) == 0 {
				continue
			}
			if m.Role != "user" || strings.TrimSpace(contentText(m)) == "" {
				return errOriginal
			}
			switch {
			case part.ImageURL != nil || strings.HasPrefix(part.MimeType, "image/"):
				data, _ := imageData(part)
				if !caps.Image || data == "" {
					return errOriginal
				}
			case strings.HasPrefix(part.MimeType, "audio/"):
				if !caps.Audio {
					return errOriginal
				}
			case isText(part.MimeType) && caps.EmbeddedContext:
			default:
				return errOriginal
			}
		}
	}
	return nil
}

// OwnsOriginal reports a durable original-program link in any workspace.
func (b *Bindings) OwnsOriginal(owner string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.loadLocked()
	for key, item := range b.items {
		if strings.HasPrefix(key, owner+"\x00") && item.Original != nil {
			return true
		}
	}
	return false
}
