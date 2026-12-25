package harness

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	acp "github.com/coder/acp-go-sdk"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"crude/agent/mcptools"
	"crude/agent/prompt"
	"crude/agent/provider"
	"crude/agent/turnloop"
	"crude/internal/buildinfo"
)

const (
	// toolBridgeFlag starts Crude as the stdio side of its tool server, for
	// an agent program that takes no HTTP tool server.
	toolBridgeFlag = "--agent-tools"
	// toolBridgeEnv holds the address that the bridge connects to. An
	// address in the arguments would show in the process list.
	toolBridgeEnv = "CRUDE_AGENT_TOOLS"
	// toolBridgeProtocol is the HTTP upgrade that turns a connection into a
	// stdio tool connection.
	toolBridgeProtocol = "crude-agent-tools"
	// toolRequestHeader numbers a tool request inside the server, so a call
	// can see that its client went away.
	toolRequestHeader = "X-Crude-Tool-Request"
	// toolProgressInterval is how often a running tool reports to a client
	// that asked for progress. Most clients end a call that reports nothing
	// for a minute.
	toolProgressInterval = 15 * time.Second
)

// toolServer gives agent programs Crude's own tools, over MCP on a loopback
// address. Each agent session has its own secret address.
type toolServer struct {
	mu     sync.Mutex
	http   *http.Server
	base   string
	links  map[string]*toolLink
	closed bool
}

// toolPlace is what the sessions of an agent program can share. Some programs
// keep one tool server for each folder and not for each session: the server of
// the newest session then answers for all sessions in that folder.
type toolPlace struct {
	proc *process
	cwd  string
}

// toolLink is the tool connection of one agent session. It serves the turn
// that runs in the session.
type toolLink struct {
	server  *toolServer
	place   toolPlace
	token   string
	mcp     *mcp.Server
	tools   *mcptools.Publisher
	handler http.Handler

	mu   sync.Mutex
	turn *turnloop.ExternalTurn
	ctx  context.Context
	// session is the agent session that got this connection.
	session string
	// closed reports that the session ended. The address still answers while
	// another session of the same place is open, because that session can use
	// it.
	closed bool
	// shared reports that a call for another session came in here. The tools
	// of the other sessions are then also the tools of this connection.
	shared bool
	// steers reports that the agent takes input during a turn. For any other
	// agent, input that waits goes with the result of a tool.
	steers   bool
	requests map[string]context.Context
	next     uint64
	// late counts the calls whose client stopped waiting; idle closes when
	// the last one ended.
	late int
	idle chan struct{}
}

// open returns a new tool connection that offers defs. It fails when this
// computer lets Crude open no loopback address: the agent then works with its
// own tools.
func (s *toolServer) open(place toolPlace, defs []provider.ToolDef, steers bool) (*toolLink, error) {
	secret := make([]byte, 24)
	if _, err := rand.Read(secret); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.listenLocked(); err != nil {
		return nil, err
	}
	link := &toolLink{server: s, place: place, token: hex.EncodeToString(secret), steers: steers, requests: map[string]context.Context{}}
	link.mcp = mcp.NewServer(&mcp.Implementation{Name: turnloop.ExternalToolServer, Title: "Crude", Version: buildinfo.Version}, &mcp.ServerOptions{
		Instructions: prompt.AgentProgramToolServer,
	})
	link.tools = mcptools.NewPublisher(link.mcp, link.call)
	link.tools.Set(defs)
	link.handler = mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return link.mcp }, nil)
	s.links[link.token] = link
	return link, nil
}

func (s *toolServer) listenLocked() error {
	if s.closed {
		return errPoolClosed
	}
	if s.http != nil {
		return nil
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return fmt.Errorf("open the tool server: %w", err)
	}
	s.base = "http://" + listener.Addr().String() + "/"
	s.links = map[string]*toolLink{}
	s.http = &http.Server{Handler: s, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = s.http.Serve(listener) }()
	return nil
}

// ServeHTTP finds the session of a request by its secret address.
func (s *toolServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	token, rest, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	s.mu.Lock()
	link := s.links[token]
	s.mu.Unlock()
	if link == nil || rest != "" {
		http.NotFound(w, r)
		return
	}
	if r.Header.Get("Upgrade") == toolBridgeProtocol {
		link.serveBridge(w)
		return
	}
	id, done := link.track(r.Context())
	defer done()
	r.Header.Set(toolRequestHeader, id)
	link.handler.ServeHTTP(w, r)
}

func (s *toolServer) close() {
	s.mu.Lock()
	s.closed = true
	links, server := s.links, s.http
	s.links, s.http = nil, nil
	s.mu.Unlock()
	for _, link := range links {
		link.closeSessions()
	}
	if server != nil {
		_ = server.Close()
	}
}

func (l *toolLink) address() string { return l.server.base + l.token }

// config names the tool server for an agent. An agent that takes no HTTP
// server starts this Crude program as a stdio server.
func (l *toolLink) config(capabilities acp.McpCapabilities, executable func() (string, error)) (acp.McpServer, error) {
	if capabilities.Http {
		return acp.McpServer{Http: &acp.McpServerHttpInline{
			Type: "http", Name: turnloop.ExternalToolServer, Url: l.address(), Headers: []acp.HttpHeader{},
		}}, nil
	}
	if executable == nil {
		executable = os.Executable
	}
	program, err := executable()
	if err != nil {
		return acp.McpServer{}, err
	}
	return acp.McpServer{Stdio: &acp.McpServerStdio{
		Name: turnloop.ExternalToolServer, Command: program, Args: []string{toolBridgeFlag},
		Env: []acp.EnvVariable{{Name: toolBridgeEnv, Value: l.address()}},
	}}, nil
}

// close ends the connection of a session. The addresses of a place answer
// nothing after its last session closed.
func (l *toolLink) close() {
	if l == nil {
		return
	}
	l.mu.Lock()
	l.closed = true
	l.mu.Unlock()
	l.server.mu.Lock()
	var ended []*toolLink
	for _, link := range l.server.links {
		if link.place != l.place {
			continue
		}
		if !link.isClosed() {
			ended = nil
			break
		}
		ended = append(ended, link)
	}
	for _, link := range ended {
		delete(l.server.links, link.token)
	}
	l.server.mu.Unlock()
	for _, link := range ended {
		link.closeSessions()
	}
}

func (l *toolLink) isClosed() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.closed
}

func (l *toolLink) closeSessions() {
	for session := range l.mcp.Sessions() {
		_ = session.Close()
	}
}

// serve makes turn the owner of the calls that arrive, or nobody when turn is
// nil.
func (l *toolLink) serve(ctx context.Context, turn *turnloop.ExternalTurn) {
	if l == nil {
		return
	}
	l.mu.Lock()
	l.ctx, l.turn = ctx, turn
	l.mu.Unlock()
	if turn != nil {
		l.offer(turn.Tools())
	}
}

// belongsTo names the agent session of the connection.
func (l *toolLink) belongsTo(session acp.SessionId) {
	if l == nil {
		return
	}
	l.mu.Lock()
	l.session = string(session)
	l.mu.Unlock()
}

// offer gives the session the tools defs, also on a connection that it shares.
func (l *toolLink) offer(defs []provider.ToolDef) {
	l.tools.Set(defs)
	for _, peer := range l.peers() {
		peer.mu.Lock()
		shared := peer.shared && peer.turn == nil
		peer.mu.Unlock()
		if shared {
			peer.tools.Set(defs)
		}
	}
}

// peers returns the other connections of the same place.
func (l *toolLink) peers() []*toolLink {
	l.server.mu.Lock()
	defer l.server.mu.Unlock()
	var out []*toolLink
	for _, link := range l.server.links {
		if link != l && link.place == l.place {
			out = append(out, link)
		}
	}
	return out
}

// running returns the connection's turn when one runs.
func (l *toolLink) running() (context.Context, *turnloop.ExternalTurn) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.turn == nil || l.ctx.Err() != nil {
		return nil, nil
	}
	return l.ctx, l.turn
}

// owner returns the connection whose turn made a call that came in on l. It is
// l, unless the agent program uses one tool server for several sessions. names
// are the texts in the metadata of the call: an agent that shares its server
// puts the id of the session there.
func (l *toolLink) owner(names []string) *toolLink {
	peers := l.peers()
	if len(peers) == 0 {
		return l
	}
	var busy []*toolLink
	for _, link := range append(peers, l) {
		if _, turn := link.running(); turn == nil {
			continue
		}
		link.mu.Lock()
		session := link.session
		link.mu.Unlock()
		if session != "" && slices.Contains(names, session) {
			return l.share(link)
		}
		busy = append(busy, link)
	}
	// A call that names no session is for the only turn that runs.
	if len(busy) == 1 {
		return l.share(busy[0])
	}
	return l
}

func (l *toolLink) share(owner *toolLink) *toolLink {
	if owner != l {
		l.mu.Lock()
		l.shared = true
		l.mu.Unlock()
	}
	return owner
}

// track remembers an HTTP request while it is open.
func (l *toolLink) track(ctx context.Context) (string, func()) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.next++
	id := strconv.FormatUint(l.next, 10)
	l.requests[id] = ctx
	return id, func() {
		l.mu.Lock()
		delete(l.requests, id)
		l.mu.Unlock()
	}
}

func (l *toolLink) requestDone(request *mcp.CallToolRequest) <-chan struct{} {
	if request.Extra == nil || request.Extra.Header == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if ctx := l.requests[request.Extra.Header.Get(toolRequestHeader)]; ctx != nil {
		return ctx.Done()
	}
	return nil
}

// call runs one of Crude's tools for the agent. The tool belongs to the turn,
// not to the request: a client that stops waiting, for example at its own time
// limit, does not stop the work, and gets the result as a message.
func (l *toolLink) call(ctx context.Context, request *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	names := metaTexts(request.Params.Meta)
	entry := l
	l = l.owner(names)
	turnCtx, turn := l.running()
	if turn == nil {
		return mcptools.Error("No turn of this session runs in Crude now."), nil
	}
	name := request.Params.Name
	arguments, ok := mcptools.Arguments(request)
	if !ok {
		return mcptools.Error("Send the tool arguments as a JSON object."), nil
	}
	callCtx, cancel := context.WithCancel(turnCtx)
	replied := make(chan turnloop.ExternalReply, 1)
	go func() {
		defer cancel()
		reply := turn.CallTool(callCtx, names, name, arguments)
		if turn.RefreshTools() {
			l.offer(turn.Tools())
		}
		replied <- reply
	}()
	ticker := time.NewTicker(toolProgressInterval)
	defer ticker.Stop()
	gone := entry.requestDone(request)
	for beats := 1; ; {
		select {
		case reply := <-replied:
			return l.result(turnCtx, turn, reply), nil
		case <-ticker.C:
			if token := request.Params.GetProgressToken(); token != nil && request.Session != nil {
				_ = request.Session.NotifyProgress(ctx, &mcp.ProgressNotificationParams{
					ProgressToken: token, Progress: float64(beats), Message: name + " still runs in Crude",
				})
				beats++
			}
		case <-ctx.Done():
			l.finishLate(turnCtx, turn, name, cancel, replied)
			return nil, ctx.Err()
		case <-gone:
			l.finishLate(turnCtx, turn, name, cancel, replied)
			return nil, errClientGone
		}
	}
}

var errClientGone = errors.New("the client closed the request")

// result gives the agent the result of a tool, with the input that waits when
// the agent takes no input during a turn in another way.
func (l *toolLink) result(ctx context.Context, turn *turnloop.ExternalTurn, reply turnloop.ExternalReply) *mcp.CallToolResult {
	content := mcptools.Content(reply.Parts)
	l.mu.Lock()
	steers := l.steers
	l.mu.Unlock()
	if !steers {
		for _, message := range turn.TakeInput(ctx) {
			content = append(content, mcptools.Content(messageParts(message))...)
		}
	}
	if len(content) == 0 {
		content = []mcp.Content{&mcp.TextContent{Text: "Done."}}
	}
	return &mcp.CallToolResult{Content: content, IsError: reply.Failed}
}

// finishLate lets a tool run on after its client stopped waiting. A tool that
// only waits ends at once: nobody needs its answer.
func (l *toolLink) finishLate(ctx context.Context, turn *turnloop.ExternalTurn, name string, cancel context.CancelFunc, replied <-chan turnloop.ExternalReply) {
	if turnloop.OnlyWaits(name) {
		cancel()
		return
	}
	l.mu.Lock()
	if l.late == 0 {
		l.idle = make(chan struct{})
	}
	l.late++
	l.mu.Unlock()
	go func() {
		reply := <-replied
		if ctx.Err() == nil {
			var text strings.Builder
			for _, part := range reply.Parts {
				text.WriteString(part.Text)
			}
			turn.Note(prompt.LateToolResult(name, text.String(), reply.Failed))
		}
		l.mu.Lock()
		l.late--
		if l.late == 0 {
			close(l.idle)
		}
		l.mu.Unlock()
	}()
}

// lateCalls returns a channel that closes when every call that its client
// left has ended, or nil when there is none.
func (l *toolLink) lateCalls() <-chan struct{} {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.late == 0 {
		return nil
	}
	return l.idle
}

func messageParts(message provider.ChatMessage) []provider.ContentPart {
	if parts := message.Content.Parts(); len(parts) > 0 {
		return parts
	}
	return []provider.ContentPart{{Type: "text", Text: message.Content.String()}}
}

// metaTexts returns the texts in the metadata of a request. An agent can put
// its own id of the tool call there, under a name of its own.
func metaTexts(meta mcp.Meta) []string {
	var out []string
	var walk func(value any)
	walk = func(value any) {
		switch value := value.(type) {
		case string:
			out = append(out, value)
		case map[string]any:
			for _, item := range value {
				walk(item)
			}
		case []any:
			for _, item := range value {
				walk(item)
			}
		}
	}
	walk(map[string]any(meta))
	return out
}

// serveBridge gives a stdio bridge its tool connection.
func (l *toolLink) serveBridge(w http.ResponseWriter) {
	conn, buffered, err := http.NewResponseController(w).Hijack()
	if err != nil {
		http.Error(w, "this connection cannot change its protocol", http.StatusInternalServerError)
		return
	}
	_ = conn.SetDeadline(time.Time{})
	if _, err := fmt.Fprintf(conn, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: %s\r\n\r\n", toolBridgeProtocol); err != nil {
		_ = conn.Close()
		return
	}
	session, err := l.mcp.Connect(context.Background(), &mcp.IOTransport{
		Reader: bridgeReader{buffered.Reader, conn}, Writer: conn, MaxLineLength: -1,
	}, nil)
	if err != nil {
		_ = conn.Close()
		return
	}
	_ = session.Wait()
}

type bridgeReader struct {
	*bufio.Reader
	io.Closer
}

// RunHelper runs Crude as the stdio side of its tool server when args ask for
// it, and reports whether they do.
func RunHelper(args []string) (int, bool) {
	if len(args) != 1 || args[0] != toolBridgeFlag {
		return 0, false
	}
	if err := runToolBridge(os.Getenv(toolBridgeEnv), os.Stdin, os.Stdout); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		return 1, true
	}
	return 0, true
}

// runToolBridge copies a stdio tool connection to and from the tool server.
func runToolBridge(address string, in io.Reader, out io.Writer) error {
	target, err := url.Parse(address)
	if err != nil || target.Scheme != "http" || target.Host == "" {
		return errors.New("Crude's tool server has no address: start this from an agent that runs in Crude")
	}
	conn, err := net.DialTimeout("tcp", target.Host, 10*time.Second)
	if err != nil {
		return fmt.Errorf("connect to Crude's tool server: %w", err)
	}
	defer func() { _ = conn.Close() }()
	if _, err := fmt.Fprintf(conn, "GET %s HTTP/1.1\r\nHost: %s\r\nConnection: Upgrade\r\nUpgrade: %s\r\n\r\n", target.RequestURI(), target.Host, toolBridgeProtocol); err != nil {
		return err
	}
	reader := bufio.NewReader(conn)
	response, err := http.ReadResponse(reader, nil)
	if err != nil {
		return err
	}
	if response.StatusCode != http.StatusSwitchingProtocols {
		return fmt.Errorf("Crude's tool server refused the connection: %s", response.Status)
	}
	received := make(chan error, 1)
	go func() {
		_, err := io.Copy(out, reader)
		received <- err
	}()
	go func() {
		_, _ = io.Copy(conn, in)
		// The agent closed its side. Answers that are on their way still
		// arrive.
		if half, ok := conn.(*net.TCPConn); ok {
			_ = half.CloseWrite()
		}
	}()
	return <-received
}
