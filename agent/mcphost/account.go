package mcphost

import (
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"crude/agent/provider"
)

// sessionTimeout closes an MCP session that sent nothing for this long.
const sessionTimeout = 30 * time.Minute

// account is one MCP client account: its access key, its MCP server and its
// clients. The server offers exactly the tools that the agent has at its
// latest step, so that a client calls the same tools as a model API would.
type account struct {
	h       *Host
	id      string
	label   string
	key     string
	address provider.DrivenAddress
	server  *mcp.Server
	handler http.Handler
	closed  chan struct{}

	// toolsMu orders tool list changes; mu guards the fields below.
	toolsMu    sync.Mutex
	mu         sync.Mutex
	tools      map[string]provider.ToolDef
	toolsReady chan struct{} // closed once tools are known
	clients    map[string]*client
}

func newAccount(h *Host, id, label, key string, address provider.DrivenAddress) *account {
	a := &account{
		h: h, id: id, label: label, key: key, address: address,
		closed: make(chan struct{}), tools: map[string]provider.ToolDef{},
		toolsReady: make(chan struct{}), clients: map[string]*client{},
	}
	a.server = mcp.NewServer(&mcp.Implementation{Name: "crude", Title: "Crude", Version: h.opts.Version}, &mcp.ServerOptions{
		Instructions: "This server is a Crude agent. Its tools are the agent's own tools: they read and change the project in " + a.folder() +
			" with the same approvals as in Crude. A person may watch and answer approvals in Crude; their messages come with tool results.",
		InitializedHandler: func(_ context.Context, request *mcp.InitializedRequest) {
			if request.Session == nil {
				return
			}
			c := a.clientFor(request.Session)
			c.attach(request.Session, clientLabel(request.Session))
			c.connect()
		},
	})
	a.server.AddReceivingMiddleware(a.middleware)
	a.handler = mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return a.server }, &mcp.StreamableHTTPOptions{
		SessionTimeout: sessionTimeout,
		// The access key guards the server. A tunnel such as Tailscale
		// sends its own host name to a local listener.
		DisableLocalhostProtection: true,
	})
	if saved := h.store.account(id); len(saved.Tools) > 0 {
		a.setTools(saved.Tools)
	}
	return a
}

// folder is the project folder of a new session.
func (a *account) folder() string {
	if a.address.Folder != "" {
		return a.address.Folder
	}
	return a.h.opts.Home
}

func (a *account) close() {
	close(a.closed)
	for session := range a.server.Sessions() {
		_ = session.Close()
	}
}

// middleware keeps each client's presence current and lets a first tool
// listing wait until the agent's tools are known.
func (a *account) middleware(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, request mcp.Request) (mcp.Result, error) {
		// A request that names no client, such as a discovery, is no sign
		// of a client unless it lists or calls tools.
		if ss, ok := request.GetSession().(*mcp.ServerSession); ok && ss != nil && method != "initialize" && (namesClient(ss) || strings.HasPrefix(method, "tools/")) {
			c := a.clientFor(ss)
			c.touch(clientLabel(ss))
			if method == "tools/list" {
				a.awaitTools(ctx, c)
			}
		}
		return next(ctx, method, request)
	}
}

func (a *account) awaitTools(ctx context.Context, c *client) {
	a.mu.Lock()
	ready := a.toolsReady
	a.mu.Unlock()
	select {
	case <-ready:
		return
	default:
	}
	c.connect()
	timer := time.NewTimer(a.h.timing.toolsWait)
	defer timer.Stop()
	select {
	case <-ready:
	case <-timer.C:
	case <-ctx.Done():
	case <-a.closed:
	}
}

// clientFor returns the client of an MCP session, by the client's name.
func (a *account) clientFor(ss *mcp.ServerSession) *client {
	name := "client"
	if params := ss.InitializeParams(); params != nil && params.ClientInfo != nil {
		name = modelName(params.ClientInfo.Name)
	}
	return a.client(name, clientLabel(ss))
}

func (a *account) client(model, label string) *client {
	a.mu.Lock()
	defer a.mu.Unlock()
	c := a.clients[model]
	if c == nil {
		c = newClient(a, model, label)
		a.clients[model] = c
	}
	return c
}

// modelName is the model ID of a client: its name in lower case, with only
// letters, digits, '.', '-' and '_'.
func modelName(name string) string {
	var out strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(name)) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '.', r == '_', r == '-':
			out.WriteRune(r)
		case out.Len() > 0 && !strings.HasSuffix(out.String(), "-"):
			out.WriteByte('-')
		}
		if out.Len() >= 64 {
			break
		}
	}
	model := strings.Trim(out.String(), "-.")
	if model == "" {
		return "client"
	}
	return model
}

func namesClient(ss *mcp.ServerSession) bool {
	params := ss.InitializeParams()
	return params != nil && params.ClientInfo != nil && strings.TrimSpace(params.ClientInfo.Name) != ""
}

// clientLabel is the name that Crude shows for the client of a session.
func clientLabel(ss *mcp.ServerSession) string {
	params := ss.InitializeParams()
	if params == nil || params.ClientInfo == nil {
		return ""
	}
	label := strings.TrimSpace(params.ClientInfo.Title)
	if label == "" {
		label = strings.TrimSpace(params.ClientInfo.Name)
	}
	return clip(strings.Map(func(r rune) rune {
		if r < ' ' || r == 0x7f {
			return -1
		}
		return r
	}, label), 64)
}

func (a *account) hasTool(name string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	_, ok := a.tools[name]
	return ok
}

// setTools offers the agent's tools of its latest step. The MCP server tells
// the clients when the list changes.
func (a *account) setTools(defs []provider.ToolDef) {
	a.toolsMu.Lock()
	defer a.toolsMu.Unlock()
	next := map[string]provider.ToolDef{}
	schemas := map[string]map[string]any{}
	for _, def := range defs {
		name := def.Function.Name
		if def.Format != nil || !validToolName(name) {
			continue
		}
		schema := map[string]any{"type": "object"}
		if len(bytes.TrimSpace(def.Function.Parameters)) > 0 {
			if err := json.Unmarshal(def.Function.Parameters, &schema); err != nil || schema["type"] != "object" {
				continue
			}
		}
		next[name] = def
		schemas[name] = schema
	}
	a.mu.Lock()
	changed := len(next) != len(a.tools)
	var remove []string
	for name, old := range a.tools {
		def, ok := next[name]
		if !ok {
			remove = append(remove, name)
			changed = true
			continue
		}
		if def.Function.Description != old.Function.Description || !bytes.Equal(def.Function.Parameters, old.Function.Parameters) {
			changed = true
		}
	}
	var add []string
	for name, def := range next {
		old, ok := a.tools[name]
		if !ok || def.Function.Description != old.Function.Description || !bytes.Equal(def.Function.Parameters, old.Function.Parameters) {
			add = append(add, name)
		}
	}
	a.tools = next
	ready := a.toolsReady
	a.mu.Unlock()
	// A waiting tool listing goes on only once every tool is in place.
	defer func() {
		if len(next) > 0 {
			select {
			case <-ready:
			default:
				close(ready)
			}
		}
	}()
	if !changed {
		return
	}
	if len(remove) > 0 {
		a.server.RemoveTools(remove...)
	}
	slices.Sort(add)
	for _, name := range add {
		def := next[name]
		a.server.AddTool(&mcp.Tool{Name: name, Description: def.Function.Description, InputSchema: schemas[name]}, a.callTool)
	}
	saved := make([]provider.ToolDef, 0, len(next))
	for _, name := range slices.Sorted(maps.Keys(next)) {
		saved = append(saved, next[name])
	}
	a.h.store.update(a.id, func(stored *storedAccount) { stored.Tools = saved })
}

// validToolName is the MCP tool name rule: 1 to 128 letters, digits, '_',
// '-' and '.'.
func validToolName(name string) bool {
	if name == "" || len(name) > 128 {
		return false
	}
	for _, r := range name {
		if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '_' && r != '-' && r != '.' {
			return false
		}
	}
	return true
}

// callTool gives one tool call of a client to the agent and waits for its
// result. The call runs in the agent's turn exactly as a model's tool call:
// it asks for approval where Crude asks, and it shows in the transcript.
func (a *account) callTool(ctx context.Context, request *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	if request.Session == nil {
		return toolError("Crude needs an MCP session for a tool call."), nil
	}
	c := a.clientFor(request.Session)
	args := "{}"
	if raw := bytes.TrimSpace(request.Params.Arguments); len(raw) > 0 && string(raw) != "null" {
		var object map[string]any
		if err := json.Unmarshal(raw, &object); err != nil {
			return toolError("The tool arguments must be a JSON object."), nil
		}
		args = string(raw)
	}
	next := &call{id: c.nextCallID(), name: request.Params.Name, args: args, done: make(chan callResult, 1), asks: make(chan *ask, 4)}
	c.enqueue(next)
	pickup := time.NewTimer(a.h.timing.pickupWait)
	defer pickup.Stop()
	for {
		select {
		case result := <-next.done:
			return &mcp.CallToolResult{Content: result.content, IsError: result.failed}, nil
		case pending := <-next.asks:
			go a.elicit(ctx, request.Session, pending)
		case <-pickup.C:
			c.stale(next)
		case <-ctx.Done():
			c.abandon(next)
			return nil, ctx.Err()
		case <-a.closed:
			return toolError("The MCP client account changed in Crude. Connect again."), nil
		}
	}
}

func toolError(text string) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}, IsError: true}
}

func (a *account) saveBinding(model, session, folder string) {
	a.h.store.update(a.id, func(stored *storedAccount) {
		if stored.Clients == nil {
			stored.Clients = map[string]storedBinding{}
		}
		stored.Clients[model] = storedBinding{Session: session, Folder: folder}
	})
}

// models lists the clients of the account: the present ones first, then the
// ones that drove a session before.
func (a *account) models() []provider.ModelInfo {
	a.mu.Lock()
	clients := make([]*client, 0, len(a.clients))
	for _, c := range a.clients {
		clients = append(clients, c)
	}
	a.mu.Unlock()
	seen := map[string]bool{}
	var present, earlier []provider.ModelInfo
	for _, c := range clients {
		c.mu.Lock()
		info := provider.ModelInfo{ID: c.model, Name: c.labelLocked()}
		live := c.presentLocked(time.Now())
		c.mu.Unlock()
		seen[c.model] = true
		if live {
			present = append(present, info)
		} else {
			earlier = append(earlier, info)
		}
	}
	for model := range a.h.store.account(a.id).Clients {
		if !seen[model] {
			earlier = append(earlier, provider.ModelInfo{ID: model, Name: model})
		}
	}
	byID := func(x, y provider.ModelInfo) int { return strings.Compare(x.ID, y.ID) }
	slices.SortFunc(present, byID)
	slices.SortFunc(earlier, byID)
	return append(present, earlier...)
}
