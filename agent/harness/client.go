package harness

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	acp "github.com/coder/acp-go-sdk"

	"crude/agent/provider"
	"crude/types/conversation"
)

// updateSink receives what an agent sends about one session during one live
// turn. It also carries out the agent's file and terminal requests, so that
// each one goes through the services and the policy of that turn.
type updateSink interface {
	update(acp.SessionUpdate)
	permission(ctx context.Context, request acp.RequestPermissionRequest) acp.RequestPermissionResponse
	form(ctx context.Context, request *acp.CreateElicitationForm) acp.CreateElicitationResponse
	// readFile reads a text file: the editor's unsaved text when the file
	// is open, otherwise the file on disk.
	readFile(ctx context.Context, path string, line, limit *uint32) (string, error)
	// writeFile writes a file through Crude's own file tool.
	writeFile(ctx context.Context, path, content string) error
	// terminalDir checks that the turn may run the command and returns the
	// folder to run it in.
	terminalDir(ctx context.Context, request acp.CreateTerminalRequest) (string, error)
}

// sessionRoute connects an ACP session of a process to Crude.
type sessionRoute struct {
	id acp.SessionId

	mu sync.Mutex
	// sink is the live turn of the session. Nil when no turn runs: then
	// Crude refuses every file and terminal request of the session.
	sink updateSink
	// config holds the session's configuration options, as the agent last
	// reported them.
	config []acp.SessionConfigOption
	// cost is the session's cumulative cost that Crude already counted.
	cost      float64
	costKnown bool
	// window is the context window in tokens that the agent last reported.
	window int
	// link gives the agent Crude's own tools in this session.
	link *toolLink
	// instructed reports that the agent has Crude's instructions.
	instructed bool
	// modes are the session's modes, for an agent that has them.
	modes acp.SessionModeState
	// commands are the slash commands that the agent offers, and offered is
	// told when they change.
	commands []conversation.AgentCommand
	offered  func([]conversation.AgentCommand)
	// deferred are messages of Crude that the agent did not get yet, because
	// a command of the person had to stand alone in its prompt.
	deferred []provider.ChatMessage
	// failures counts the prompts in a row that the agent refused.
	failures int
}

// maxSessionFailures is the number of refused prompts in a row after which
// Crude gives up an agent session and starts a new one with the conversation.
const maxSessionFailures = 2

// failed counts a refused prompt and reports whether the session is lost.
func (r *sessionRoute) failed() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.failures++
	return r.failures >= maxSessionFailures
}

func (r *sessionRoute) answered() {
	r.mu.Lock()
	r.failures = 0
	r.mu.Unlock()
}

func (r *sessionRoute) setSink(sink updateSink) {
	r.mu.Lock()
	r.sink = sink
	r.mu.Unlock()
}

func (r *sessionRoute) current() updateSink {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.sink
}

// clientHandler is Crude's side of an ACP connection: it answers the agent's
// requests and routes its session updates.
type clientHandler struct {
	p *process

	mu     sync.Mutex
	routes map[acp.SessionId]*sessionRoute

	terminals *terminals
}

var _ acp.Client = (*clientHandler)(nil)

func newClientHandler(p *process) *clientHandler {
	return &clientHandler{p: p, routes: make(map[acp.SessionId]*sessionRoute), terminals: newTerminals()}
}

// route returns the route of a session and makes it when it is new.
func (c *clientHandler) route(id acp.SessionId) *sessionRoute {
	c.mu.Lock()
	defer c.mu.Unlock()
	route, ok := c.routes[id]
	if !ok {
		route = &sessionRoute{id: id}
		c.routes[id] = route
	}
	return route
}

func (c *clientHandler) find(id acp.SessionId) *sessionRoute {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.routes[id]
}

func (c *clientHandler) forget(id acp.SessionId) {
	c.mu.Lock()
	route := c.routes[id]
	delete(c.routes, id)
	c.mu.Unlock()
	if route != nil {
		route.toolLink().close()
	}
	c.terminals.releaseSession(id)
}

// close ends all that the program's sessions hold in Crude.
func (c *clientHandler) close() {
	c.terminals.closeAll()
	c.mu.Lock()
	routes := make([]*sessionRoute, 0, len(c.routes))
	for _, route := range c.routes {
		routes = append(routes, route)
	}
	c.mu.Unlock()
	for _, route := range routes {
		route.toolLink().close()
	}
}

func (c *clientHandler) SessionUpdate(_ context.Context, n acp.SessionNotification) error {
	if route := c.find(n.SessionId); route != nil {
		route.observe(n.Update)
		if sink := route.current(); sink != nil {
			sink.update(n.Update)
		}
	}
	return nil
}

func (c *clientHandler) RequestPermission(ctx context.Context, request acp.RequestPermissionRequest) (acp.RequestPermissionResponse, error) {
	if route := c.find(request.SessionId); route != nil {
		if sink := route.current(); sink != nil {
			return sink.permission(ctx, request), nil
		}
	}
	// No turn of this session is running, so nobody can answer.
	return acp.RequestPermissionResponse{Outcome: acp.NewRequestPermissionOutcomeCancelled()}, nil
}

// liveSink returns the live turn of a session. A request of an unknown or
// closed session, or one that arrives when no turn runs, has nobody who
// allowed it, so Crude refuses it and changes nothing.
func (c *clientHandler) liveSink(id acp.SessionId) (updateSink, error) {
	route := c.find(id)
	if route == nil {
		return nil, acp.NewResourceNotFound(string(id))
	}
	sink := route.current()
	if sink == nil {
		return nil, acp.NewInvalidRequest(map[string]any{"session": string(id), "error": "no turn of this session is running"})
	}
	return sink, nil
}

// errIsolated refuses a clean room's request for this computer's files or
// terminals. Crude offered neither, and the trampoline refuses such requests
// before they arrive here; this is the second wall.
var errIsolated = acp.NewInvalidRequest(map[string]any{"error": "a clean room cannot reach the files or terminals of this computer"})

func (c *clientHandler) ReadTextFile(ctx context.Context, request acp.ReadTextFileRequest) (acp.ReadTextFileResponse, error) {
	if c.p.isolated {
		return acp.ReadTextFileResponse{}, errIsolated
	}
	if !filepath.IsAbs(request.Path) {
		return acp.ReadTextFileResponse{}, acp.NewInvalidParams(map[string]any{"path": "the path must be absolute"})
	}
	sink, err := c.liveSink(request.SessionId)
	if err != nil {
		return acp.ReadTextFileResponse{}, err
	}
	content, err := sink.readFile(ctx, request.Path, request.Line, request.Limit)
	if err != nil {
		return acp.ReadTextFileResponse{}, hostError(request.Path, err)
	}
	return acp.ReadTextFileResponse{Content: content}, nil
}

// hostError turns an error of a file or terminal request into the protocol's
// error.
func hostError(path string, err error) error {
	var request *acp.RequestError
	switch {
	case errors.As(err, &request):
		return request
	case errors.Is(err, os.ErrNotExist):
		return acp.NewResourceNotFound(path)
	case errors.Is(err, errTurnEnded), errors.Is(err, errNotAllowed):
		return hostFailure(acp.NewInvalidRequest(map[string]any{"error": err.Error()}), err)
	}
	return hostFailure(acp.NewInternalError(map[string]any{"error": err.Error()}), err)
}

// hostFailure puts the reason in the message. Agent programs show only the
// message to their model, which can then correct its request.
func hostFailure(failure *acp.RequestError, err error) error {
	failure.Message = err.Error()
	return failure
}

var (
	// errTurnEnded refuses a request that arrives after the person stopped
	// the turn.
	errTurnEnded = errors.New("the turn has stopped")
	// errNotAllowed refuses a request that the turn's policy or the person
	// does not allow.
	errNotAllowed = errors.New("not allowed in this turn")
)

// readTextFile reads a file, or the lines from line (1-based) on, at most
// limit lines.
func readTextFile(path string, line, limit *uint32) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil {
		return "", err
	}
	if info.IsDir() {
		return "", fmt.Errorf("%s is a folder", path)
	}
	if line == nil && limit == nil {
		// The agent asked for the whole file; it pages with line and limit
		// when it wants less.
		data, err := io.ReadAll(file)
		return string(data), err
	}
	return readLines(path, file, line, limit)
}

// readLines reads the lines from line (1-based) on, at most limit lines.
func readLines(path string, source io.Reader, line, limit *uint32) (string, error) {
	first := uint32(1)
	if line != nil && *line > 0 {
		first = *line
	}
	reader := bufio.NewReaderSize(source, 64<<10)
	var out strings.Builder
	var number, taken uint32
	for limit == nil || taken < *limit {
		text, err := reader.ReadString('\n')
		if err != nil && err != io.EOF {
			return "", fmt.Errorf("read %s: %w", path, err)
		}
		if text != "" {
			number++
			if number >= first {
				out.WriteString(text)
				taken++
			}
		}
		if err == io.EOF {
			break
		}
	}
	return out.String(), nil
}

func (c *clientHandler) WriteTextFile(ctx context.Context, request acp.WriteTextFileRequest) (acp.WriteTextFileResponse, error) {
	if c.p.isolated {
		return acp.WriteTextFileResponse{}, errIsolated
	}
	if !filepath.IsAbs(request.Path) {
		return acp.WriteTextFileResponse{}, acp.NewInvalidParams(map[string]any{"path": "the path must be absolute"})
	}
	sink, err := c.liveSink(request.SessionId)
	if err != nil {
		return acp.WriteTextFileResponse{}, err
	}
	if err := sink.writeFile(ctx, request.Path, request.Content); err != nil {
		return acp.WriteTextFileResponse{}, hostError(request.Path, err)
	}
	return acp.WriteTextFileResponse{}, nil
}

func (c *clientHandler) CreateElicitation(ctx context.Context, request acp.CreateElicitationRequest) (acp.CreateElicitationResponse, error) {
	// Crude shows a form of a session as its own questions, during a turn
	// of that session. Crude offers no URL mode, and a form outside a
	// session or a turn has nobody to answer it, so it is cancelled.
	if form := request.Form; form != nil && form.Session != nil {
		if route := c.find(form.Session.SessionId); route != nil {
			if sink := route.current(); sink != nil {
				return sink.form(ctx, form), nil
			}
		}
	}
	if request.Form == nil {
		return acp.CreateElicitationResponse{Decline: &acp.CreateElicitationDecline{Action: "decline"}}, nil
	}
	return acp.CreateElicitationResponse{Cancel: &acp.CreateElicitationCancel{Action: "cancel"}}, nil
}

func (c *clientHandler) CompleteElicitation(context.Context, acp.CompleteElicitationNotification) error {
	return nil
}

func (c *clientHandler) CreateTerminal(ctx context.Context, request acp.CreateTerminalRequest) (acp.CreateTerminalResponse, error) {
	if c.p.isolated {
		return acp.CreateTerminalResponse{}, errIsolated
	}
	sink, err := c.liveSink(request.SessionId)
	if err != nil {
		return acp.CreateTerminalResponse{}, err
	}
	dir, err := sink.terminalDir(ctx, request)
	if err != nil {
		return acp.CreateTerminalResponse{}, hostError(request.Command, err)
	}
	route := c.find(request.SessionId)
	// The terminal is kept only while its session is still open: a session
	// that is released while the command starts never gets it.
	live := func() bool { return route != nil && c.find(request.SessionId) == route }
	id, err := c.terminals.create(request, dir, live)
	if err != nil {
		return acp.CreateTerminalResponse{}, acp.NewInternalError(map[string]any{"error": err.Error()})
	}
	return acp.CreateTerminalResponse{TerminalId: id}, nil
}

func (c *clientHandler) TerminalOutput(_ context.Context, request acp.TerminalOutputRequest) (acp.TerminalOutputResponse, error) {
	term, err := c.terminals.get(request.SessionId, request.TerminalId)
	if err != nil {
		return acp.TerminalOutputResponse{}, err
	}
	output, truncated, status := term.snapshot()
	return acp.TerminalOutputResponse{Output: output, Truncated: truncated, ExitStatus: status}, nil
}

func (c *clientHandler) WaitForTerminalExit(ctx context.Context, request acp.WaitForTerminalExitRequest) (acp.WaitForTerminalExitResponse, error) {
	term, err := c.terminals.get(request.SessionId, request.TerminalId)
	if err != nil {
		return acp.WaitForTerminalExitResponse{}, err
	}
	select {
	case <-term.exited:
	case <-ctx.Done():
		return acp.WaitForTerminalExitResponse{}, ctx.Err()
	}
	_, _, status := term.snapshot()
	response := acp.WaitForTerminalExitResponse{}
	if status != nil {
		response.ExitCode, response.Signal = status.ExitCode, status.Signal
	}
	return response, nil
}

func (c *clientHandler) KillTerminal(_ context.Context, request acp.KillTerminalRequest) (acp.KillTerminalResponse, error) {
	term, err := c.terminals.get(request.SessionId, request.TerminalId)
	if err != nil {
		return acp.KillTerminalResponse{}, err
	}
	term.kill()
	return acp.KillTerminalResponse{}, nil
}

func (c *clientHandler) ReleaseTerminal(_ context.Context, request acp.ReleaseTerminalRequest) (acp.ReleaseTerminalResponse, error) {
	if err := c.terminals.release(request.SessionId, request.TerminalId); err != nil {
		return acp.ReleaseTerminalResponse{}, err
	}
	return acp.ReleaseTerminalResponse{}, nil
}
