package harness

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	acp "github.com/coder/acp-go-sdk"
)

// maxReadBytes bounds one fs/read_text_file answer. Agents read in pages;
// a larger file is an error, not a silent cut.
const maxReadBytes = 16 << 20

// updateSink receives what an agent sends about one session.
type updateSink interface {
	update(acp.SessionUpdate)
	permission(ctx context.Context, request acp.RequestPermissionRequest) acp.RequestPermissionResponse
	form(ctx context.Context, request *acp.CreateElicitationForm) acp.CreateElicitationResponse
}

// sessionRoute connects an ACP session of a process to Crude.
type sessionRoute struct {
	id acp.SessionId

	mu   sync.Mutex
	sink updateSink
	// write writes a file for the agent through Crude's own file tools, so
	// the change is in Local History and an undo restores it. Nil writes
	// the file directly.
	write func(ctx context.Context, path, content string) error
	// config holds the session's configuration options, as the agent last
	// reported them.
	config []acp.SessionConfigOption
	// cost is the session's cumulative cost that Crude already counted.
	cost      float64
	costKnown bool
}

func (r *sessionRoute) setSink(sink updateSink) {
	r.mu.Lock()
	r.sink = sink
	r.mu.Unlock()
}

func (r *sessionRoute) current() (updateSink, func(context.Context, string, string) error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.sink, r.write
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
	delete(c.routes, id)
	c.mu.Unlock()
	c.terminals.releaseSession(id)
}

func (c *clientHandler) closeTerminals() { c.terminals.closeAll() }

func (c *clientHandler) SessionUpdate(_ context.Context, n acp.SessionNotification) error {
	if route := c.find(n.SessionId); route != nil {
		if sink, _ := route.current(); sink != nil {
			sink.update(n.Update)
		}
	}
	return nil
}

func (c *clientHandler) RequestPermission(ctx context.Context, request acp.RequestPermissionRequest) (acp.RequestPermissionResponse, error) {
	if route := c.find(request.SessionId); route != nil {
		if sink, _ := route.current(); sink != nil {
			return sink.permission(ctx, request), nil
		}
	}
	// No turn of this session is running, so nobody can answer.
	return acp.RequestPermissionResponse{Outcome: acp.NewRequestPermissionOutcomeCancelled()}, nil
}

func (c *clientHandler) ReadTextFile(_ context.Context, request acp.ReadTextFileRequest) (acp.ReadTextFileResponse, error) {
	if !filepath.IsAbs(request.Path) {
		return acp.ReadTextFileResponse{}, acp.NewInvalidParams(map[string]any{"path": "the path must be absolute"})
	}
	content, err := readTextFile(request.Path, request.Line, request.Limit)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return acp.ReadTextFileResponse{}, acp.NewResourceNotFound(request.Path)
		}
		return acp.ReadTextFileResponse{}, acp.NewInternalError(map[string]any{"error": err.Error()})
	}
	return acp.ReadTextFileResponse{Content: content}, nil
}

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
		if info.Size() > maxReadBytes {
			return "", fmt.Errorf("%s is larger than %d MiB; read it in parts", path, maxReadBytes>>20)
		}
		data, err := os.ReadFile(path)
		return string(data), err
	}
	first := uint32(1)
	if line != nil && *line > 0 {
		first = *line
	}
	reader := bufio.NewReaderSize(file, 64<<10)
	var out strings.Builder
	var number, taken uint32
	for {
		text, err := reader.ReadString('\n')
		if text != "" {
			number++
			if number >= first {
				if limit != nil && taken >= *limit {
					break
				}
				out.WriteString(text)
				taken++
				if out.Len() > maxReadBytes {
					return "", fmt.Errorf("the lines asked for in %s are larger than %d MiB", path, maxReadBytes>>20)
				}
			}
		}
		if err != nil {
			break
		}
	}
	return out.String(), nil
}

func (c *clientHandler) WriteTextFile(ctx context.Context, request acp.WriteTextFileRequest) (acp.WriteTextFileResponse, error) {
	if !filepath.IsAbs(request.Path) {
		return acp.WriteTextFileResponse{}, acp.NewInvalidParams(map[string]any{"path": "the path must be absolute"})
	}
	var write func(context.Context, string, string) error
	if route := c.find(request.SessionId); route != nil {
		_, write = route.current()
	}
	var err error
	if write != nil {
		err = write(ctx, request.Path, request.Content)
	} else {
		err = writeFileDirect(request.Path, request.Content)
	}
	if err != nil {
		return acp.WriteTextFileResponse{}, acp.NewInternalError(map[string]any{"error": err.Error()})
	}
	return acp.WriteTextFileResponse{}, nil
}

func writeFileDirect(path, content string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	mode := os.FileMode(0o644)
	if info, err := os.Stat(path); err == nil {
		mode = info.Mode().Perm()
	}
	return writeFileAtomic(path, []byte(content), mode)
}

func (c *clientHandler) CreateElicitation(ctx context.Context, request acp.CreateElicitationRequest) (acp.CreateElicitationResponse, error) {
	// Crude shows a form of a session as its own questions, during a turn
	// of that session. Crude offers no URL mode, and a form outside a
	// session or a turn has nobody to answer it, so it is cancelled.
	if form := request.Form; form != nil && form.Session != nil {
		if route := c.find(form.Session.SessionId); route != nil {
			if sink, _ := route.current(); sink != nil {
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
	id, err := c.terminals.create(ctx, request)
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
