package harness

import (
	"context"
	"errors"
	"fmt"
	rand2 "math/rand/v2"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"crude/agent/provider"
	"crude/agent/turnloop"

	acp "github.com/coder/acp-go-sdk"
)

// errCleanRoomHistory refuses to import from a clean room: its sessions are
// Crude sessions already.
var errCleanRoomHistory = errors.New("a clean room keeps its conversations as Crude sessions, so it has no sessions to import")

// maxListedSessions bounds one session list, so an agent with a very long
// history cannot make Crude page without end.
const maxListedSessions = 1000

// AgentSession is a session that an agent program keeps in its own history.
type AgentSession struct {
	ID        string
	Title     string
	Cwd       string
	UpdatedAt time.Time
	// CrudeSession is the Crude session that already holds this session, or
	// empty.
	CrudeSession string
}

// Sessions lists the sessions that an agent program keeps for a folder,
// newest first. cwd must be absolute.
func (h *Harness) Sessions(ctx context.Context, p *provider.Provider, cwd string) ([]AgentSession, error) {
	if !filepath.IsAbs(cwd) {
		return nil, errors.New("the folder must be an absolute path")
	}
	address, err := p.AgentAddress()
	if err != nil {
		return nil, err
	}
	if address.CleanRoom != nil {
		return nil, errCleanRoomHistory
	}
	proc, err := h.Pool.get(ctx, address, cwd)
	if err != nil {
		return nil, err
	}
	defer proc.release()
	if proc.init.AgentCapabilities.SessionCapabilities.List == nil {
		return nil, fmt.Errorf("%s cannot list its sessions", proc.command.displayName())
	}
	var sessions []AgentSession
	var cursor *string
	for len(sessions) < maxListedSessions {
		request := acp.ListSessionsRequest{Cwd: &cwd, Cursor: cursor}
		response, err := proc.conn.ListSessions(ctx, request)
		if err != nil && isAuthRequired(err) {
			if err := authenticate(ctx, proc, err); err != nil {
				return nil, err
			}
			response, err = proc.conn.ListSessions(ctx, request)
		}
		if err != nil {
			if isAuthRequired(err) {
				return nil, turnloop.ExternalSetupError(authError(proc, err))
			}
			return nil, proc.failure("list its sessions", err)
		}
		for _, info := range response.Sessions {
			// An agent can ignore the folder filter; keep only this folder.
			if info.Cwd != "" && filepath.Clean(info.Cwd) != filepath.Clean(cwd) {
				continue
			}
			session := AgentSession{ID: string(info.SessionId), Cwd: info.Cwd}
			session.CrudeSession, _ = h.Bindings.FindSession(address.ID(), session.ID)
			if info.Title != nil {
				session.Title = strings.TrimSpace(*info.Title)
			}
			if info.UpdatedAt != nil {
				if at, err := time.Parse(time.RFC3339, *info.UpdatedAt); err == nil {
					session.UpdatedAt = at
				}
			}
			sessions = append(sessions, session)
		}
		if response.NextCursor == nil || *response.NextCursor == "" || (cursor != nil && *cursor == *response.NextCursor) {
			break
		}
		cursor = response.NextCursor
	}
	sort.SliceStable(sessions, func(i, j int) bool { return sessions[i].UpdatedAt.After(sessions[j].UpdatedAt) })
	return sessions, nil
}

// History opens a session of an agent program and returns its conversation
// as Crude transcript messages. model is the model that the messages name.
func (h *Harness) History(ctx context.Context, p *provider.Provider, model, sessionID, cwd string) ([]provider.ChatMessage, error) {
	if !filepath.IsAbs(cwd) {
		return nil, errors.New("the folder must be an absolute path")
	}
	if strings.TrimSpace(sessionID) == "" {
		return nil, errors.New("no agent session is selected")
	}
	address, err := p.AgentAddress()
	if err != nil {
		return nil, err
	}
	if address.CleanRoom != nil {
		return nil, errCleanRoomHistory
	}
	// A process of its own reads the history. The pool's process may serve
	// this session already, and an agent replays a session only when it
	// loads it. The next turn opens the session in the pool's process.
	command, err := h.Pool.Installer.Resolve(ctx, address)
	if err != nil {
		return nil, turnloop.ExternalSetupError(err)
	}
	proc, err := startProcess(ctx, address.String(), command)
	if err != nil {
		return nil, err
	}
	defer func() { _ = proc.close() }()
	if !proc.init.AgentCapabilities.LoadSession {
		return nil, fmt.Errorf("%s cannot open its earlier sessions", proc.command.displayName())
	}
	id := acp.SessionId(sessionID)
	route := proc.client.route(id)
	sink := &historySink{ctx: ctx, proc: proc, route: route, agent: &turnloop.Agent{Provider: p, Model: model}}
	route.setSink(sink)
	defer route.setSink(nil)
	request := acp.LoadSessionRequest{SessionId: id, Cwd: cwd, McpServers: []acp.McpServer{}}
	_, err = proc.conn.LoadSession(ctx, request)
	if err != nil && isAuthRequired(err) {
		if err := authenticate(ctx, proc, err); err != nil {
			return nil, err
		}
		sink.reset()
		_, err = proc.conn.LoadSession(ctx, request)
	}
	if err != nil {
		if isAuthRequired(err) {
			return nil, turnloop.ExternalSetupError(authError(proc, err))
		}
		return nil, proc.failure("open its session", err)
	}
	return sink.close(), nil
}

// Adopt records that a Crude session continues an agent session from the
// agent's own history. Its main agent's next turn resumes that session and
// sends only what follows lastMessage, the InternalID of the last imported
// message.
func (h *Harness) Adopt(crudeSession string, p *provider.Provider, agentSession, cwd, lastMessage string) error {
	address, err := p.AgentAddress()
	if err != nil {
		return err
	}
	return h.Runner.Bindings.Put(crudeSession, "", Binding{
		Agent: address.ID(), Session: agentSession, Cwd: cwd, Synced: lastMessage, Imported: true,
	})
}

// historySink turns a replayed agent session into transcript messages. The
// agent's output between two user messages goes through a recording turn,
// so it becomes the same messages as a live turn makes.
type historySink struct {
	ctx   context.Context
	proc  *process
	route *sessionRoute
	agent *turnloop.Agent

	out  []provider.ChatMessage
	user strings.Builder
	turn *turnSink
}

func (s *historySink) reset() {
	s.out, s.turn = nil, nil
	s.user.Reset()
}

func (s *historySink) update(update acp.SessionUpdate) {
	switch {
	case update.UserMessageChunk != nil:
		s.endTurn()
		s.user.WriteString(blockText(update.UserMessageChunk.Content))
	case update.AgentMessageChunk != nil, update.AgentThoughtChunk != nil,
		update.ToolCall != nil, update.ToolCallUpdate != nil, update.Notice != nil:
		s.endUser()
		if s.turn == nil {
			s.turn = newTurnSink(s.ctx, turnloop.NewRecordingTurn(s.agent), s.proc, s.route)
		}
		s.turn.update(update)
	case update.ConfigOptionUpdate != nil:
		s.route.setConfig(update.ConfigOptionUpdate.ConfigOptions)
	}
	// A plan, usage and mode belong to the agent's past turns. Crude shows
	// the plan and usage of the turns that it runs.
}

func (s *historySink) endUser() {
	text := s.user.String()
	s.user.Reset()
	if strings.TrimSpace(text) == "" {
		return
	}
	message := provider.NewTextMessage("user", text)
	message.Origin = provider.OriginHuman
	message.InternalID = fmt.Sprintf("msg-%016x%016x", rand2.Uint64(), rand2.Uint64())
	s.out = append(s.out, message)
}

func (s *historySink) endTurn() {
	if s.turn == nil {
		return
	}
	s.out = append(s.out, s.turn.turn.Close()...)
	s.turn = nil
}

func (s *historySink) close() []provider.ChatMessage {
	s.endUser()
	s.endTurn()
	out := s.out
	s.out = nil
	return out
}

// permission refuses: a replay asks nothing.
func (s *historySink) permission(context.Context, acp.RequestPermissionRequest) acp.RequestPermissionResponse {
	return acp.RequestPermissionResponse{Outcome: acp.NewRequestPermissionOutcomeCancelled()}
}

// form cancels: nobody answers during a replay.
func (s *historySink) form(context.Context, *acp.CreateElicitationForm) acp.CreateElicitationResponse {
	return acp.CreateElicitationResponse{Cancel: &acp.CreateElicitationCancel{Action: "cancel"}}
}

// A replay is not a turn: nobody allowed the agent to read, write or run
// anything, so each such request is refused.
func (s *historySink) readFile(context.Context, string, *uint32, *uint32) (string, error) {
	return "", errReplay
}

func (s *historySink) writeFile(context.Context, string, string) error { return errReplay }

func (s *historySink) terminalDir(context.Context, acp.CreateTerminalRequest) (string, error) {
	return "", errReplay
}

var errReplay = fmt.Errorf("the agent is replaying its history: %w", errNotAllowed)
