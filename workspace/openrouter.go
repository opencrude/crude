package workspace

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"reflect"
	"sync"
	"time"

	"crude/agent/provider"
)

// PublicOpenRouterDirectory reads the public directory without using any
// account. Only an explicit, account-free provider inspection requests it.
func (w *Workspace) PublicOpenRouterDirectory(ctx context.Context) (provider.OpenRouterDirectory, error) {
	return w.openRouter.lookup(ctx, directoryKey{}, provider.FromPreset("openrouter", "", ""))
}

// PrepareOpenRouterDirectory captures the same account as model discovery.
// Routing edits (including incomplete rules) do not affect a directory GET.
func (w *Workspace) PrepareOpenRouterDirectory(account provider.Account, model string) func(context.Context) (provider.OpenRouterDirectory, error) {
	account = directoryConnection(provider.CloneAccount(account))
	draft := account
	if w.sessionCfg != nil && w.sessionCfg.AccountManager != nil {
		if saved, ok := w.sessionCfg.AccountManager.Account(account.ID); ok && reflect.DeepEqual(directoryConnection(saved), account) {
			// Bind the original account so removal or reconnection revokes it.
			draft = saved
		}
	}
	p, err := w.draftConnection(draft)
	return func(ctx context.Context) (provider.OpenRouterDirectory, error) {
		if err != nil {
			return provider.OpenRouterDirectory{}, err
		}
		// Cache keys include endpoint, headers and credential identity without
		// keeping a second copy of secrets in the cache or writing them to disk.
		raw, err := json.Marshal(account)
		if err != nil {
			return provider.OpenRouterDirectory{}, err
		}
		key := directoryKey{connection: sha256.Sum256(raw), model: model}
		return w.openRouter.lookup(ctx, key, p)
	}
}

func directoryConnection(a provider.Account) provider.Account {
	a.Label, a.ModelTiers = "", nil
	a.Connection.OpenRouter, a.Connection.ExtraBody = nil, nil
	return a
}

type directoryKey struct {
	connection [sha256.Size]byte
	model      string
}

type directoryEntry struct {
	result provider.OpenRouterDirectory
	read   time.Time
}

type directoryRead struct {
	done   chan struct{}
	result provider.OpenRouterDirectory
	err    error
}

// One bounded, memory-only cache per workspace. A cancelled reader cannot
// strand another shell or install the result of an abandoned request.
type openRouterCache struct {
	mu      sync.Mutex
	entries map[directoryKey]directoryEntry
	running map[directoryKey]*directoryRead
}

func (c *openRouterCache) lookup(ctx context.Context, key directoryKey, p *provider.Provider) (provider.OpenRouterDirectory, error) {
	ttl := time.Minute
	if key.model == "" {
		ttl = 10 * time.Minute
	}
	for {
		if err := ctx.Err(); err != nil {
			return provider.OpenRouterDirectory{}, err
		}
		c.mu.Lock()
		if c.entries == nil {
			c.entries = make(map[directoryKey]directoryEntry)
			c.running = make(map[directoryKey]*directoryRead)
		}
		old, cached := c.entries[key]
		if cached && time.Since(old.read) < ttl {
			c.mu.Unlock()
			return old.result, nil
		}
		if read := c.running[key]; read != nil {
			c.mu.Unlock()
			select {
			case <-ctx.Done():
				return provider.OpenRouterDirectory{}, ctx.Err()
			case <-read.done:
				if read.err == context.Canceled || read.err == context.DeadlineExceeded {
					continue // The first caller left. Do not lose this caller's request.
				}
				return read.result, read.err
			}
		}
		read := &directoryRead{done: make(chan struct{})}
		c.running[key] = read
		c.mu.Unlock()

		result, err := p.FetchOpenRouterDirectory(ctx, key.model)
		c.mu.Lock()
		defer c.mu.Unlock()
		delete(c.running, key)
		switch {
		case ctx.Err() != nil:
			read.err = ctx.Err()
		case err != nil && cached:
			read.result = old.result
			read.result.Stale = true
		case err != nil:
			read.err = err
		default:
			read.result = result
			c.store(key, result)
		}
		close(read.done)
		return read.result, read.err
	}
}

func (c *openRouterCache) store(key directoryKey, result provider.OpenRouterDirectory) {
	const maxDirectories = 64
	if _, cached := c.entries[key]; !cached && len(c.entries) >= maxDirectories {
		var oldest directoryKey
		var read time.Time
		for k, entry := range c.entries {
			if read.IsZero() || entry.read.Before(read) {
				oldest, read = k, entry.read
			}
		}
		delete(c.entries, oldest)
	}
	c.entries[key] = directoryEntry{result: result, read: time.Now()}
}
