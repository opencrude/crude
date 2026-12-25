package mcphost

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"crude/agent/mcptools"
	"crude/agent/prompt"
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

	tools    *mcptools.Publisher
	requests mcptools.Requests

	mu         sync.Mutex
	toolsReady chan struct{} // closed once tools are known
	clients    map[string]*client
}

func newAccount(h *Host, id, label, key string, address provider.DrivenAddress) *account {
	a := &account{
		h: h, id: id, label: label, key: key, address: address,
		closed:     make(chan struct{}),
		toolsReady: make(chan struct{}), clients: map[string]*client{},
	}
	a.server = mcp.NewServer(&mcp.Implementation{Name: "crude", Title: "Crude", Version: h.opts.Version}, &mcp.ServerOptions{
		Instructions: a.instructions(a.folder()),
		InitializedHandler: func(_ context.Context, request *mcp.InitializedRequest) {
			if request.Session == nil {
				return
			}
			c := a.clientFor(request.Session)
			c.attach(request.Session, clientLabel(request.Session))
			c.connect()
		},
	})
	a.tools = mcptools.NewPublisher(a.server, a.callTool)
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

// instructions tells a client how to work with the agent in folder.
func (a *account) instructions(folder string) string {
	return prompt.MCPClient(folder, a.h.store.account(a.id).Environment, prompt.GuidanceFiles(folder))
}

// welcome gives a client that opens a connection the instructions for the
// folder of its own session.
func (a *account) welcome(request mcp.Request, result mcp.Result) {
	opened, ok := result.(*mcp.InitializeResult)
	if !ok {
		return
	}
	folder := a.folder()
	if params, ok := request.GetParams().(*mcp.InitializeParams); ok && params != nil && params.ClientInfo != nil {
		if saved := a.h.store.account(a.id).Clients[modelName(params.ClientInfo.Name)]; saved.Folder != "" {
			folder = saved.Folder
		}
	}
	opened.Instructions = a.instructions(folder)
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
			if method == "tools/list" || method == "tools/call" {
				a.awaitTools(ctx, c)
			}
		}
		result, err := next(ctx, method, request)
		if method == "initialize" && err == nil {
			a.welcome(request, result)
		}
		return result, err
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

// setTools offers the agent's tools of its latest step. The MCP server tells
// the clients when the list changes.
func (a *account) setTools(tools []mcptools.Tool) {
	offered, changed := a.tools.Set(tools)
	if len(offered) > 0 {
		// A waiting tool listing goes on only once every tool is in place.
		a.mu.Lock()
		select {
		case <-a.toolsReady:
		default:
			close(a.toolsReady)
		}
		a.mu.Unlock()
	}
	if changed {
		a.h.store.update(a.id, func(stored *storedAccount) { stored.Tools = offered })
	}
}

// setEnvironment keeps what the agent's system prompt says about the computer,
// for the instructions of the next connection.
func (a *account) setEnvironment(text string) {
	if text != "" && a.h.store.account(a.id).Environment != text {
		a.h.store.update(a.id, func(stored *storedAccount) { stored.Environment = text })
	}
}

// callTool gives one tool call of a client to the agent.
func (a *account) callTool(ctx context.Context, request *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	if request.Session == nil {
		return mcptools.Error("Crude needs an MCP session for a tool call."), nil
	}
	arguments, ok := mcptools.Arguments(request)
	if !ok {
		return mcptools.Error("The tool arguments must be a JSON object."), nil
	}
	return a.clientFor(request.Session).serve(ctx, request, arguments)
}

func (a *account) saveClient(model string, change func(*storedClient)) {
	a.h.store.update(a.id, func(stored *storedAccount) {
		if stored.Clients == nil {
			stored.Clients = map[string]storedClient{}
		}
		client := stored.Clients[model]
		change(&client)
		stored.Clients[model] = client
	})
}

func (a *account) saveBinding(model, session, folder string) {
	a.saveClient(model, func(client *storedClient) { client.Session, client.Folder = session, folder })
}

func (a *account) saveLimit(model string, limit time.Duration) {
	a.saveClient(model, func(client *storedClient) { client.AnswerLimit = limit })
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
