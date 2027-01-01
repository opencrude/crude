package provider

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"reflect"
	"sync"

	"crude/internal/network"
)

// Account is an application-global connection and credential identity. It owns
// its complete request configuration; presets only seed new accounts and are
// never a live inheritance source. ProviderID is attribution, not a reference
// to another saved configuration. OAuth.AccountID is the remote identity.
type Account struct {
	// ModelTiers is a shell projection, not account configuration.
	ModelTiers TierRoster        `json:"-"`
	ID         string            `json:"id"`
	ProviderID string            `json:"provider_id"`
	Label      string            `json:"label"`
	APIKey     string            `json:"api_key,omitempty"`
	OAuth      *OAuthCredentials `json:"oauth,omitempty"`
	Connection Template          `json:"connection"`
}

// HasModelAPI reports whether Crude, rather than an external application,
// builds this account's model requests. No credentials or network calls are needed.
func (a Account) HasModelAPI() bool {
	if a.ProviderID == "" {
		return false
	}
	id, ok := canonicalProtocolID(a.Connection.StandardForModel("", a.ProviderID))
	return ok && (&Provider{StandardName: id}).HasModelAPI()
}

// NewAccountID produces an unpredictable stable identity for a new account.
func NewAccountID() (string, error) { return randomHex(16) }

func cloneAccount(a Account) Account {
	return CloneAccount(a)
}

type accountSlot struct {
	// Serializes refreshes for this account without blocking other accounts.
	refreshMu sync.Mutex
	account   Account // guarded by AccountManager.mu
	plan      planReads
	search    *webSearchGeneration
}

// AccountManager owns the current account set, and coordinates refreshes across
// independently constructed providers and session config copies. The persist
// callback must durably store the supplied rotated account (and must not call
// back into this manager); an unsuccessful write never exposes the new token.
type AccountManager struct {
	*accountStore
	route *network.Route
}

// accountStore is the state that every view of the accounts shares.
type accountStore struct {
	mu       sync.RWMutex
	accounts map[string]*accountSlot
	persist  func(Account) error
}

func NewAccountManager(accounts map[string]Account, persist func(Account) error) *AccountManager {
	m := &AccountManager{accountStore: &accountStore{persist: persist}}
	m.Replace(accounts)
	return m
}

// Via returns the same accounts for work that reaches the network by route.
// Every provider bound through the result uses that route.
func (m *AccountManager) Via(route *network.Route) *AccountManager {
	if m == nil {
		return nil
	}
	return &AccountManager{accountStore: m.accountStore, route: route}
}

// Route returns the route of providers bound here. Nil is the application's.
func (m *AccountManager) Route() *network.Route {
	if m == nil {
		return nil
	}
	return m.route
}

// Snapshot returns detached copies: modifying a credential in the result never
// changes the manager's authority.
func (m *AccountManager) Snapshot() map[string]Account {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make(map[string]Account, len(m.accounts))
	for id, slot := range m.accounts {
		out[id] = cloneAccount(slot.account)
	}
	return out
}

// Label returns an account's label without copying its credentials.
func (m *AccountManager) Label(id string) (string, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	slot, ok := m.accounts[id]
	if !ok {
		return "", false
	}
	return slot.account.Label, true
}

func (m *AccountManager) Account(id string) (Account, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	slot, ok := m.accounts[id]
	if !ok {
		return Account{}, false
	}
	return cloneAccount(slot.account), true
}

// Replace installs an application-config snapshot. A changed credential or
// removed account invalidates prior bindings and any in-flight refresh. Label
// edits preserve the binding and its refresh coordination.
func (m *AccountManager) Replace(accounts map[string]Account) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.replaceLocked(accounts)
}

// Commit serializes a durable account-store change with refresh persistence.
// The callback receives a detached live snapshot and must durably persist the
// returned account set before returning; it must not call this manager. Failed
// commits leave existing bindings and credentials untouched.
func (m *AccountManager) Commit(save func(map[string]Account) (map[string]Account, error)) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	current := make(map[string]Account, len(m.accounts))
	for id, slot := range m.accounts {
		current[id] = cloneAccount(slot.account)
	}
	updated, err := save(current)
	if err != nil {
		return err
	}
	m.replaceLocked(updated)
	return nil
}

func (m *AccountManager) replaceLocked(accounts map[string]Account) {
	next := make(map[string]*accountSlot, len(accounts))
	for id, input := range accounts {
		if id == "" || input.ID != id || input.ProviderID == "" {
			continue
		}
		account := cloneAccount(input)
		old := m.accounts[id]
		sameAccess := old != nil && sameAccountAccess(old.account, account)
		if sameAccess && reflect.DeepEqual(old.account.Connection.OpenRouter, account.Connection.OpenRouter) {
			if accountCompactionMethod(old.account) != accountCompactionMethod(account) {
				currentSupport().cancelFlights(id)
			}
			old.account = account
			next[id] = old
		} else {
			search := new(webSearchGeneration)
			if sameAccess {
				// Search keys already distinguish the effective route for each
				// model. Editing one rule need not forget every other model.
				search = old.search
			}
			next[id] = &accountSlot{account: account, plan: newPlanReads(), search: search}
		}
	}
	for id, old := range m.accounts {
		if next[id] != old {
			if err := errors.Join(currentSupport().clearAccount(id, true), activeLearnedLimits().forget(id)); err != nil {
				slog.Warn("Could not forget account compaction checks", "error", err)
			}
		}
	}
	m.accounts = next
}

func sameAccountAccess(a, b Account) bool {
	if a.ProviderID != b.ProviderID || a.APIKey != b.APIKey || (a.OAuth == nil) != (b.OAuth == nil) ||
		a.Connection.ProviderURL != b.Connection.ProviderURL || a.Connection.AuthType != b.Connection.AuthType ||
		a.Connection.AuthHeader != b.Connection.AuthHeader || a.Connection.APIStandard != b.Connection.APIStandard ||
		!maps.Equal(a.Connection.Headers, b.Connection.Headers) || !reflect.DeepEqual(a.Connection.ExtraBody, b.Connection.ExtraBody) {
		return false
	}
	return a.OAuth == nil || *a.OAuth == *b.OAuth
}

func compactionCredential(a Account) string {
	id := a.APIKey
	if a.OAuth != nil {
		id = a.OAuth.AccountID
	}
	sum := sha256.Sum256([]byte(id))
	return hex.EncodeToString(sum[:])
}
func accountCompactionMethod(a Account) string {
	if a.Connection.Protocol != nil {
		return a.Connection.Protocol.Compaction
	}
	return ""
}

type accountBinding struct {
	manager *AccountManager
	id      string
	slot    *accountSlot
}

var errAccountChanged = errors.New("the account changed. Try the new connection")

func (b *accountBinding) revoked() error {
	return fmt.Errorf("account %q was removed or reconnected: %w", b.id, errAccountChanged)
}

func (p *Provider) boundAccount() *accountBinding {
	p.authMu.RLock()
	defer p.authMu.RUnlock()
	return p.binding
}

// lockCurrent orders registration and publication against replacement.
// Take the account lock before a store lock, never across a capacity wait,
// credential refresh or HTTP request. Standalone providers have no binding.
func (b *accountBinding) lockCurrent() error {
	if b == nil {
		return nil
	}
	b.manager.mu.RLock()
	if b.manager.accounts[b.id] != b.slot {
		b.manager.mu.RUnlock()
		return b.revoked()
	}
	return nil
}

func (b *accountBinding) unlock() {
	if b != nil {
		b.manager.mu.RUnlock()
	}
}

func (b *accountBinding) check() error {
	if err := b.lockCurrent(); err != nil {
		return err
	}
	b.unlock()
	return nil
}

// Bind connects a provider instance to exactly one account. Replacing or
// removing that account revokes this binding; callers must explicitly rebind
// after reconnecting, never silently switch to another identity.
func (m *AccountManager) Bind(p *Provider, accountID string) error {
	if p == nil || accountID == "" {
		return fmt.Errorf("account: provider and account ID are required")
	}
	m.mu.RLock()
	slot, ok := m.accounts[accountID]
	if !ok {
		m.mu.RUnlock()
		return fmt.Errorf("account %q not found; reconnect or select an account", accountID)
	}
	if slot.account.ProviderID != p.ID {
		m.mu.RUnlock()
		return fmt.Errorf("account %q belongs to provider %q, not %q", accountID, slot.account.ProviderID, p.ID)
	}
	// Check the complete account template before applying role overrides.
	// Headers and extra fields can select an upstream project or route.
	connection := slot.account.Connection
	if !reflect.DeepEqual(p.openRouter, connection.OpenRouter) {
		m.mu.RUnlock()
		return fmt.Errorf("account %q routing changed. Try again with the current settings", accountID)
	}
	protocol, _ := canonicalProtocolID(connection.APIStandard)
	var dial DialSettings
	if connection.Dialer != nil {
		dial = *connection.Dialer
	}
	if connection.ProviderURL != "" && (p.BaseURL != connection.ProviderURL || p.authType != connection.AuthType ||
		p.authHeader != connection.AuthHeader || p.ProtocolID() != protocol || p.dial != dial ||
		!reflect.DeepEqual(p.protocolSettings, connection.Protocol) || !maps.Equal(p.headers, connection.Headers) ||
		!reflect.DeepEqual(p.extraBody, map[string]any(connection.ExtraBody))) {
		m.mu.RUnlock()
		return fmt.Errorf("account %q connection changed while binding; retry with the current connection", accountID)
	}
	p.authMu.Lock()
	p.binding = &accountBinding{manager: m, id: accountID, slot: slot}
	p.oauth = nil
	p.APIKey = ""
	p.AccountID = accountID
	p.route = m.route
	p.compactionCredential = compactionCredential(slot.account)
	p.authMu.Unlock()
	m.mu.RUnlock()
	return nil
}

func (b *accountBinding) snapshot() (Account, error) {
	if err := b.lockCurrent(); err != nil {
		return Account{}, err
	}
	defer b.unlock()
	return cloneAccount(b.slot.account), nil
}

func (b *accountBinding) auth(ctx context.Context) (AuthContext, error) {
	ctx = b.manager.route.Context(ctx)
	b.slot.refreshMu.Lock()
	defer b.slot.refreshMu.Unlock()
	account, err := b.snapshot()
	if err != nil {
		return AuthContext{}, err
	}
	if account.OAuth != nil && account.OAuth.RefreshToken != "" && account.OAuth.expiredSoon() {
		fresh, err := RefreshOpenAIToken(ctx, account.OAuth.RefreshToken)
		if err != nil {
			return AuthContext{}, err
		}
		rotated := cloneAccount(account)
		mergeOAuth(rotated.OAuth, fresh)
		m := b.manager
		m.mu.Lock()
		if m.accounts[b.id] != b.slot {
			m.mu.Unlock()
			return AuthContext{}, b.revoked()
		}
		// Hold the commit lock over disk persistence, not the network request.
		// Replace cannot remove/reconnect this account between the durable
		// write and installation of the refreshed credentials.
		if m.persist == nil {
			m.mu.Unlock()
			return AuthContext{}, fmt.Errorf("account %q: no token persistence callback", b.id)
		}
		// Label edits can occur while refresh is in flight; preserve them.
		rotated.Label = b.slot.account.Label
		rotated.Connection = CloneTemplate(b.slot.account.Connection)
		if err := m.persist(cloneAccount(rotated)); err != nil {
			m.mu.Unlock()
			return AuthContext{}, fmt.Errorf("persist refreshed account %q: %w", b.id, err)
		}
		b.slot.account = rotated
		m.mu.Unlock()
		account = rotated
	}
	// Validate once more so a removal after refresh never lends old
	// credentials to a subsequent HTTP request.
	if err := b.check(); err != nil {
		return AuthContext{}, err
	}
	return accountAuth(account), nil
}

func accountAuth(account Account) AuthContext {
	key := account.APIKey
	if account.OAuth != nil && account.OAuth.AccessToken != "" {
		key = account.OAuth.AccessToken
	}
	return AuthContext{APIKey: key, OAuth: account.OAuth}
}

func mergeOAuth(dst, fresh *OAuthCredentials) {
	dst.AccessToken = fresh.AccessToken
	if fresh.RefreshToken != "" {
		dst.RefreshToken = fresh.RefreshToken
	}
	if fresh.IDToken != "" {
		dst.IDToken = fresh.IDToken
	}
	if fresh.Email != "" {
		dst.Email = fresh.Email
	}
	dst.ExpiresAt = fresh.ExpiresAt
	if fresh.AccountID != "" {
		dst.AccountID = fresh.AccountID
	}
}
