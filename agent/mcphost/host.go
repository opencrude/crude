package mcphost

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"crude/agent/provider"
	"crude/agent/turnloop"
	"crude/core/coreclient"
)

// Logger receives the host's diagnostics.
type Logger interface {
	Info(area, event string, kv ...any)
	Warn(area, event string, kv ...any)
}

// Options connects the host to the core.
type Options struct {
	// Dial opens a client connection to the core with the given client ID.
	Dial func(ctx context.Context, id string) (*coreclient.Client, error)
	// Home is the project folder of a new session when the account names
	// none.
	Home string
	// StorePath keeps the clients' sessions and the last tool lists.
	StorePath string
	// Version is the Crude version that the server reports.
	Version string
	Logger  Logger
}

// minimumKey is the shortest access key that the server takes.
const minimumKey = 16

// Host serves MCP for every MCP client account. It is the turn loop's
// driver and the model lister of these accounts.
type Host struct {
	opts   Options
	ctx    context.Context
	cancel context.CancelFunc
	store  *store
	link   *coreLink
	oauth  *oauth
	timing timing

	mu        sync.Mutex
	accounts  map[string]*account
	listeners map[string]*listener
	issues    map[string]error
	closed    bool
}

type listener struct {
	address string
	server  *http.Server
}

// New makes the host and installs it as the driver of MCP client accounts.
func New(opts Options) *Host {
	ctx, cancel := context.WithCancel(context.Background())
	h := &Host{
		opts: opts, ctx: ctx, cancel: cancel,
		store: openStore(opts.StorePath), timing: defaultTiming,
		link:     &coreLink{dial: opts.Dial},
		accounts: map[string]*account{}, listeners: map[string]*listener{},
		issues: map[string]error{},
	}
	h.link.changed = h.workspaceChanged
	h.oauth = &oauth{h: h}
	turnloop.SetDriver(h)
	provider.SetDrivenModelLister(h.listModels)
	go h.supervise()
	return h
}

// Close stops every listener and ends the turns of the driven agents.
func (h *Host) Close() {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return
	}
	h.closed = true
	accounts, listeners := h.accounts, h.listeners
	h.accounts, h.listeners = map[string]*account{}, map[string]*listener{}
	h.mu.Unlock()
	turnloop.SetDriver(nil)
	provider.SetDrivenModelLister(nil)
	for _, l := range listeners {
		_ = l.server.Close()
	}
	for _, a := range accounts {
		a.close()
	}
	h.cancel()
	h.link.close()
}

// Configure serves the MCP client accounts among accounts and stops serving
// the others. It returns why a listener could not start.
func (h *Host) Configure(accounts map[string]provider.Account) error {
	type wanted struct {
		label, key string
		address    provider.DrivenAddress
	}
	want := map[string]wanted{}
	var problems []error
	for id, account := range accounts {
		if !strings.EqualFold(account.Connection.APIStandard, provider.DrivenProtocolID) {
			continue
		}
		address, err := provider.ParseDrivenAddress(account.Connection.ProviderURL)
		if err != nil {
			problems = append(problems, fmt.Errorf("MCP client account %s: %w", accountName(account), err))
			continue
		}
		if len(account.APIKey) < minimumKey {
			problems = append(problems, fmt.Errorf("MCP client account %s needs an access key of at least %d characters", accountName(account), minimumKey))
			continue
		}
		want[id] = wanted{label: accountName(account), key: account.APIKey, address: address}
	}
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return nil
	}
	var stale []*account
	for id, current := range h.accounts {
		next, ok := want[id]
		if !ok || next.key != current.key || next.address != current.address {
			stale = append(stale, current)
			delete(h.accounts, id)
			continue
		}
		current.label = next.label
	}
	for id, next := range want {
		if h.accounts[id] == nil {
			h.accounts[id] = newAccount(h, id, next.label, next.key, next.address)
		}
	}
	addresses := map[string]bool{}
	for _, a := range h.accounts {
		addresses[a.address.Listen] = true
	}
	var stop []*listener
	for address, l := range h.listeners {
		if !addresses[address] {
			stop = append(stop, l)
			delete(h.listeners, address)
		}
	}
	for address := range h.issues {
		if !addresses[address] {
			delete(h.issues, address)
		}
	}
	var start []string
	for address := range addresses {
		if h.listeners[address] == nil {
			start = append(start, address)
		}
	}
	h.mu.Unlock()
	ids := map[string]bool{}
	for id := range want {
		ids[id] = true
	}
	h.store.keep(ids)
	for _, l := range stop {
		_ = l.server.Close()
	}
	for _, a := range stale {
		a.close()
	}
	slices.Sort(start)
	for _, address := range start {
		if err := h.listen(address); err != nil {
			problems = append(problems, err)
		}
	}
	return errors.Join(problems...)
}

func accountName(account provider.Account) string {
	if account.Label != "" {
		return account.Label
	}
	return account.ID
}

func (h *Host) listen(address string) error {
	ln, err := net.Listen("tcp", address)
	if err != nil {
		err = fmt.Errorf("the MCP server cannot listen on %s: %w", address, err)
		h.mu.Lock()
		h.issues[address] = err
		h.mu.Unlock()
		return err
	}
	server := &http.Server{
		Handler:           http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { h.serve(address, w, r) }),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
	}
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		_ = ln.Close()
		return nil
	}
	delete(h.issues, address)
	h.listeners[address] = &listener{address: address, server: server}
	h.mu.Unlock()
	h.info("listening", "address", address)
	go func() {
		if err := server.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			h.warn("serve_failed", "address", address, "error", err.Error())
		}
	}()
	return nil
}

// Serving reports whether apps can reach the server now.
func (h *Host) Serving() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.listeners) > 0
}

// Release ends the turns whose app waits and runs nothing, and closes the link
// to the core when no app needs it, so that the core can stop. An app that
// calls a tool later starts a new turn. It reports whether it ended something.
func (h *Host) Release() bool {
	released, working := false, false
	for _, c := range h.clients() {
		ended, runs := c.release()
		released, working = released || ended, working || runs
	}
	return !working && h.link.closeNow() || released
}

func (h *Host) clients() []*client {
	h.mu.Lock()
	accounts := slices.Collect(maps.Values(h.accounts))
	h.mu.Unlock()
	var out []*client
	for _, a := range accounts {
		a.mu.Lock()
		out = slices.AppendSeq(out, maps.Values(a.clients))
		a.mu.Unlock()
	}
	return out
}

// Issues reports the listeners that could not start.
func (h *Host) Issues() []error {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []error
	for _, address := range slices.Sorted(maps.Keys(h.issues)) {
		out = append(out, h.issues[address])
	}
	return out
}

// serve finds the account of a request: by the access key in the path,
// /mcp/<key>, or by the access key or a sign-in token as a bearer token on
// /mcp. The rest of the paths are the sign-in of apps.
func (h *Host) serve(address string, w http.ResponseWriter, r *http.Request) {
	// An app that runs in a browser calls the server from its own origin.
	// The access key, not the origin, guards the server.
	header := w.Header()
	header.Set("Access-Control-Allow-Origin", "*")
	if r.Method == http.MethodOptions {
		header.Set("Access-Control-Allow-Methods", "GET, HEAD, POST, DELETE, OPTIONS")
		header.Set("Access-Control-Allow-Headers", "Authorization, Content-Type, Accept, Last-Event-ID, Mcp-Session-Id, Mcp-Protocol-Version, Mcp-Method, Mcp-Name")
		header.Set("Access-Control-Max-Age", "3600")
		w.WriteHeader(http.StatusNoContent)
		return
	}
	header.Set("Access-Control-Expose-Headers", "Mcp-Session-Id, Mcp-Protocol-Version, WWW-Authenticate")
	var a *account
	inPath := strings.HasPrefix(r.URL.Path, pathMCP+"/")
	switch {
	case h.oauth.serve(address, w, r):
		return
	case inPath:
		key, _, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, pathMCP+"/"), "/")
		a = h.accountByKey(address, key)
	case r.URL.Path == pathMCP:
		if scheme, token, ok := strings.Cut(r.Header.Get("Authorization"), " "); ok && strings.EqualFold(scheme, "Bearer") {
			token = strings.TrimSpace(token)
			if a = h.accountByKey(address, token); a == nil {
				a, _ = h.oauth.accountByToken(address, token, "access")
			}
		}
	default:
		http.NotFound(w, r)
		return
	}
	switch {
	case wantsPage(r) && (a != nil || !inPath):
		serverPage(w)
	case a == nil && inPath:
		// Signing in cannot help an address with a wrong key.
		http.Error(w, "This address does not hold a valid access key. Get a new MCP address in Crude: open the MCP client account in Settings and turn on New access key.", http.StatusUnauthorized)
	case a == nil:
		header.Set("WWW-Authenticate", `Bearer realm="crude", resource_metadata="`+h.publicBase(address, r)+pathResource+pathMCP+`", scope="`+oauthScope+`"`)
		http.Error(w, "Sign in to Crude, or use the MCP address that Crude shows in Settings.", http.StatusUnauthorized)
	case r.Method == http.MethodHead:
		// Some apps look with HEAD whether an address answers.
		header.Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
	default:
		defer a.requests.Track(r)()
		a.handler.ServeHTTP(w, r)
	}
}

func (h *Host) accountByKey(address, key string) *account {
	if len(key) < minimumKey {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	var found *account
	for _, a := range h.accounts {
		if a.address.Listen == address && subtle.ConstantTimeCompare([]byte(a.key), []byte(key)) == 1 {
			found = a
		}
	}
	return found
}

func (h *Host) account(id string) *account {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.accounts[id]
}

// RunTurn implements turnloop.ExternalRunner: the client of the turn's account
// works in the turn.
func (h *Host) RunTurn(ctx context.Context, turn *turnloop.ExternalTurn) (turnloop.ExternalStop, error) {
	if turn.Agent == nil || turn.Agent.Provider == nil {
		return "", turnloop.ExternalSetupError(errors.New("the turn has no account"))
	}
	a := h.account(turn.Agent.Provider.AccountID)
	if a == nil {
		turn.Text("", "Crude's MCP server does not serve this account now. Open the MCP client account in Settings to see why.")
		return turnloop.ExternalEndTurn, nil
	}
	model := strings.TrimSpace(turn.Agent.Model)
	if model == "" {
		model = "client"
	}
	return a.client(model, "").run(ctx, turn)
}

func (h *Host) listModels(_ context.Context, p *provider.Provider) ([]provider.ModelInfo, error) {
	a := h.account(p.AccountID)
	if a == nil {
		return nil, nil
	}
	return a.models(), nil
}

// supervise closes the core link when no client needs it, so that the core
// can stop when nothing else uses it.
func (h *Host) supervise() {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-h.ctx.Done():
			return
		case <-ticker.C:
		}
		h.link.closeIdle(slices.ContainsFunc(h.clients(), (*client).busy))
	}
}

func (h *Host) info(event string, kv ...any) {
	if h.opts.Logger != nil {
		h.opts.Logger.Info("MCP", event, kv...)
	}
}

func (h *Host) warn(event string, kv ...any) {
	if h.opts.Logger != nil {
		h.opts.Logger.Warn("MCP", event, kv...)
	}
}
