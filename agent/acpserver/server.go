package acpserver

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"crude/agent/sessiondb"
	"crude/core/coreclient"
	"crude/core/coreprotocol"
	"crude/types/conversation"
	"crude/workspace"
)

// Options connects the ACP server to a Crude core.
type Options struct {
	// Dial opens a client connection to the core with the given client ID.
	Dial func(ctx context.Context, id string) (*coreclient.Client, error)
	// Root is the workspace for a session request whose cwd is empty.
	Root string
	// Version is the Crude version that the server reports.
	Version string
}

// Session modes. Crude asks before risky steps by default; plan mode only
// plans; auto mode runs every step without asking.
const (
	modeAsk  = "default"
	modePlan = "plan"
	modeAuto = "auto"
)

// Config option IDs.
const (
	optionModel = "model"
	optionMode  = "mode"
)

// historyPage is the number of earlier transcript rows read in one call
// when a session is loaded.
const historyPage = 200

type server struct {
	ctx     context.Context
	client  *coreclient.Client
	conn    *acp.AgentSideConnection
	ready   chan struct{} // closed once conn is set
	root    string
	version string

	mu       sync.Mutex
	spaces   map[string]*space
	sessions map[string]*live
	revision uint64 // draft revision for submitted input; guarded by the space lock of the caller

	// forms is true when the client takes form elicitations, so that an
	// agent's questions go to the user as one form with free-text answers.
	forms bool

	catalogMu sync.Mutex
	catalog   *catalog
}

// Serve runs Crude as an ACP agent on in and out until the client closes
// the connection, the core connection ends, or ctx ends.
func Serve(ctx context.Context, opts Options, in io.Reader, out io.Writer) error {
	if opts.Dial == nil {
		return errors.New("acpserver: no core dialer")
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	client, err := opts.Dial(ctx, "acp-"+randomID())
	if err != nil {
		return err
	}
	defer client.Close()
	s := &server{ctx: ctx, client: client, root: opts.Root, version: opts.Version, ready: make(chan struct{}), spaces: map[string]*space{}, sessions: map[string]*live{}}
	s.conn = acp.NewAgentSideConnection(s, out, in)
	close(s.ready)
	select {
	case <-s.peer().Done():
	case <-client.Done():
		return errors.New("the connection to Crude ended")
	case <-ctx.Done():
	}
	return nil
}

// peer returns the client connection. The connection reads requests as
// soon as it exists, so a handler can run before Serve has stored it.
func (s *server) peer() *acp.AgentSideConnection {
	<-s.ready
	return s.conn
}

func randomID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

var (
	_ acp.Agent                    = (*server)(nil)
	_ acp.AgentLoader              = (*server)(nil)
	_ acp.AgentUnstableForkSession = (*server)(nil)
	_ acp.ExtensionMethodHandler   = (*server)(nil)
)

func (s *server) Initialize(_ context.Context, req acp.InitializeRequest) (acp.InitializeResponse, error) {
	s.mu.Lock()
	s.forms = req.ClientCapabilities.Elicitation != nil && req.ClientCapabilities.Elicitation.Form != nil
	s.mu.Unlock()
	return acp.InitializeResponse{
		ProtocolVersion: acp.ProtocolVersionNumber,
		AgentInfo:       &acp.Implementation{Name: "crude", Title: new("Crude"), Version: s.version},
		AgentCapabilities: acp.AgentCapabilities{
			LoadSession:        true,
			PromptCapabilities: acp.PromptCapabilities{EmbeddedContext: true, Image: true, Audio: true},
			SessionCapabilities: acp.SessionCapabilities{
				Close:        &acp.SessionCloseCapabilities{},
				Fork:         &acp.SessionForkCapabilities{},
				List:         &acp.SessionListCapabilities{},
				Resume:       &acp.SessionResumeCapabilities{},
				SystemPrompt: &acp.SessionSystemPromptCapabilities{},
			},
		},
		AuthMethods: []acp.AuthMethod{},
		Meta:        map[string]json.RawMessage{"steering": json.RawMessage(`{"supported":true}`)},
	}, nil
}

// Authenticate has nothing to do: Crude keeps its own accounts.
func (s *server) Authenticate(context.Context, acp.AuthenticateRequest) (acp.AuthenticateResponse, error) {
	return acp.AuthenticateResponse{}, nil
}

func (s *server) Logout(context.Context, acp.LogoutRequest) (acp.LogoutResponse, error) {
	return acp.LogoutResponse{}, nil
}

func (s *server) rootFor(cwd string) (string, error) {
	root := strings.TrimSpace(cwd)
	if root == "" {
		root = s.root
	}
	if root == "" {
		return "", acp.NewInvalidParams(map[string]string{"error": "The session needs a working directory."})
	}
	if !filepath.IsAbs(root) {
		return "", acp.NewInvalidParams(map[string]string{"error": "The working directory must be an absolute path."})
	}
	return filepath.Clean(root), nil
}

func (s *server) NewSession(ctx context.Context, req acp.NewSessionRequest) (acp.NewSessionResponse, error) {
	root, err := s.rootFor(req.Cwd)
	if err != nil {
		return acp.NewSessionResponse{}, err
	}
	sp, err := s.attach(ctx, root)
	if err != nil {
		return acp.NewSessionResponse{}, err
	}
	selection := workspace.InvocationSelection{Instructions: systemText(req.SystemPrompt)}
	if value, ok := initialValue(req.ConfigOptions, optionModel); ok {
		selection.AccountID, selection.Model = splitModel(value)
	}
	l, err := s.start(ctx, sp, coreprotocol.NewSession, &coreprotocol.InvocationSessionRequest{Selection: selection}, false)
	if err != nil {
		return acp.NewSessionResponse{}, err
	}
	if value, ok := initialValue(req.ConfigOptions, optionMode); ok {
		if err := l.setMode(ctx, value); err != nil {
			return acp.NewSessionResponse{}, err
		}
	}
	options, modes := s.describe(ctx, l)
	return acp.NewSessionResponse{SessionId: acp.SessionId(l.id), ConfigOptions: options, Modes: modes}, nil
}

func (s *server) LoadSession(ctx context.Context, req acp.LoadSessionRequest) (acp.LoadSessionResponse, error) {
	l, err := s.open(ctx, req.Cwd, string(req.SessionId), true)
	if err != nil {
		return acp.LoadSessionResponse{}, err
	}
	options, modes := s.describe(ctx, l)
	return acp.LoadSessionResponse{ConfigOptions: options, Modes: modes}, nil
}

func (s *server) ResumeSession(ctx context.Context, req acp.ResumeSessionRequest) (acp.ResumeSessionResponse, error) {
	l, err := s.open(ctx, req.Cwd, string(req.SessionId), false)
	if err != nil {
		return acp.ResumeSessionResponse{}, err
	}
	options, modes := s.describe(ctx, l)
	return acp.ResumeSessionResponse{ConfigOptions: options, Modes: modes}, nil
}

func (s *server) UnstableForkSession(ctx context.Context, req acp.UnstableForkSessionRequest) (acp.UnstableForkSessionResponse, error) {
	root, err := s.rootFor(req.Cwd)
	if err != nil {
		return acp.UnstableForkSessionResponse{}, err
	}
	sp, err := s.attach(ctx, root)
	if err != nil {
		return acp.UnstableForkSessionResponse{}, err
	}
	l, err := s.start(ctx, sp, coreprotocol.ForkSession, &coreprotocol.InvocationSessionRequest{SessionID: string(req.SessionId)}, false)
	if err != nil {
		return acp.UnstableForkSessionResponse{}, err
	}
	options, modes := s.describe(ctx, l)
	return acp.UnstableForkSessionResponse{SessionId: acp.SessionId(l.id), ConfigOptions: options, Modes: modes}, nil
}

// open attaches a saved session. With replay, the client gets the whole
// conversation as session updates before open returns.
func (s *server) open(ctx context.Context, cwd, id string, replay bool) (*live, error) {
	root, err := s.rootFor(cwd)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	if l := s.sessions[id]; l != nil && l.sp.root == root && !replay {
		s.mu.Unlock()
		return l, nil
	}
	s.mu.Unlock()
	sp, err := s.attach(ctx, root)
	if err != nil {
		return nil, err
	}
	return s.start(ctx, sp, coreprotocol.OpenSession, &coreprotocol.InvocationSessionRequest{SessionID: id}, replay)
}

// start runs one session lifecycle call and binds the session to this
// connection once its main agent is in the replica.
func (s *server) start(ctx context.Context, sp *space, method string, in *coreprotocol.InvocationSessionRequest, replay bool) (*live, error) {
	var result workspace.NewSessionResult
	if err := sp.call(ctx, method, in, &result); err != nil {
		return nil, lifecycleError(err)
	}
	if err := resultError(result); err != nil {
		return nil, err
	}
	var agentID string
	err := sp.wait(ctx, func() bool {
		owner := sp.view.SessionsByID[result.SessionID]
		agentID = result.OrchID
		if agentID == "" && owner != nil {
			agentID = owner.AgentID
		}
		node := sp.view.AgentMgr.Node(agentID)
		return agentID != "" && node != nil && node.State != nil
	})
	if err != nil {
		return nil, err
	}
	var older []conversation.Message
	var before *sessiondb.TranscriptCursor
	if replay {
		sp.mu.Lock()
		if owner := sp.view.SessionsByID[result.SessionID]; owner != nil && owner.HistoryBefore != nil {
			cursor := *owner.HistoryBefore
			before = &cursor
		}
		sp.mu.Unlock()
		if older, err = s.history(ctx, sp, agentID, before); err != nil {
			return nil, err
		}
	}
	sp.mu.Lock()
	if old := sp.sessions[result.SessionID]; old != nil {
		old.stop()
	}
	l := newLive(s, sp, result.SessionID, agentID)
	if replay {
		for _, m := range older {
			if m.Role == conversation.RoleTool {
				m.ToolStatus = storedToolStatus(m)
			}
			l.message(m)
		}
		l.sync()
	} else {
		l.prime()
	}
	l.mode, l.model = l.currentMode(), l.currentModel()
	sp.sessions[l.id] = l
	// The client must have every replayed update before the response.
	sent := make(chan struct{})
	l.push(func(context.Context) { close(sent) })
	sp.mu.Unlock()

	s.mu.Lock()
	old := s.sessions[l.id]
	s.sessions[l.id] = l
	s.mu.Unlock()
	if old != nil && old.sp != sp {
		old.sp.mu.Lock()
		if old.sp.sessions[old.id] == old {
			delete(old.sp.sessions, old.id)
		}
		old.stop()
		old.sp.mu.Unlock()
	}
	select {
	case <-sent:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return l, nil
}

// history reads the stored rows before the live window, oldest first.
func (s *server) history(ctx context.Context, sp *space, agentID string, before *sessiondb.TranscriptCursor) ([]conversation.Message, error) {
	var pages [][]conversation.Message
	for before != nil {
		var page coreprotocol.ChatHistoryPage
		if err := sp.call(ctx, coreprotocol.ReadChatHistory, &coreprotocol.ChatHistoryRequest{AgentID: agentID, Before: before, Limit: historyPage}, &page); err != nil {
			return nil, err
		}
		pages = append(pages, page.Messages)
		if len(page.Messages) == 0 || (page.Before != nil && *page.Before == *before) {
			break
		}
		before = page.Before
	}
	var rows []conversation.Message
	for _, page := range slices.Backward(pages) {
		rows = append(rows, page...)
	}
	return rows, nil
}

func lifecycleError(err error) error {
	if fault, ok := errors.AsType[*coreprotocol.Fault](err); ok {
		if fault.Code == "session_missing" {
			return acp.NewResourceNotFound(map[string]string{"error": fault.Message})
		}
		return acp.NewInternalError(map[string]string{"error": fault.Message, "code": fault.Code})
	}
	return err
}

func resultError(result workspace.NewSessionResult) error {
	switch {
	case result.Missing:
		return acp.NewResourceNotFound(map[string]string{"error": nonEmpty(result.Error, "Crude has no session with this ID.")})
	case result.NeedsAccount:
		return acp.NewAuthRequired(map[string]string{"error": nonEmpty(result.Error, "Add an account in Crude before you start a session.")})
	case result.NeedsModel:
		return acp.NewInvalidParams(map[string]string{"error": nonEmpty(result.Error, "Select a model for this session.")})
	case result.Busy:
		return acp.NewInternalError(map[string]string{"error": nonEmpty(result.Error, "Crude is busy. Try again.")})
	case result.Error != "":
		return acp.NewInternalError(map[string]string{"error": result.Error})
	case result.SessionID == "":
		return acp.NewInternalError(map[string]string{"error": "Crude did not return a session."})
	}
	return nil
}

func nonEmpty(value, fallback string) string {
	if strings.TrimSpace(value) != "" {
		return value
	}
	return fallback
}

func (s *server) session(id acp.SessionId) (*live, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if l := s.sessions[string(id)]; l != nil {
		return l, nil
	}
	return nil, acp.NewResourceNotFound(map[string]string{"error": "This session is not open. Load or resume it first."})
}

func (s *server) ListSessions(ctx context.Context, req acp.ListSessionsRequest) (acp.ListSessionsResponse, error) {
	root, err := s.rootFor(deref(req.Cwd))
	if err != nil {
		return acp.ListSessionsResponse{}, err
	}
	sp, err := s.attach(ctx, root)
	if err != nil {
		return acp.ListSessionsResponse{}, err
	}
	var registry coreprotocol.SessionRegistry
	if err := sp.call(ctx, coreprotocol.ListSessions, &coreprotocol.Empty{}, &registry); err != nil {
		return acp.ListSessionsResponse{}, err
	}
	metas := make([]sessiondb.SessionMeta, 0, len(registry))
	for _, meta := range registry {
		if meta.Depth > 0 || meta.ParentSessionID.Valid && meta.ParentSessionID.String != "" {
			continue
		}
		if meta.ProjectPath != "" && filepath.Clean(meta.ProjectPath) != root {
			continue
		}
		metas = append(metas, meta)
	}
	sort.SliceStable(metas, func(i, j int) bool { return lastUsed(metas[i]) > lastUsed(metas[j]) })
	start := 0
	if req.Cursor != nil && *req.Cursor != "" {
		start = len(metas)
		for i, meta := range metas {
			if meta.ID == *req.Cursor {
				start = i + 1
				break
			}
		}
	}
	const pageSize = 100
	end := min(start+pageSize, len(metas))
	out := acp.ListSessionsResponse{Sessions: make([]acp.SessionInfo, 0, end-start)}
	for _, meta := range metas[start:end] {
		info := acp.SessionInfo{SessionId: acp.SessionId(meta.ID), Cwd: nonEmpty(meta.ProjectPath, root)}
		title := sessionTitle(meta)
		if title == "" {
			title = sp.firstPrompt(meta.ID)
		}
		if title != "" {
			info.Title = &title
		}
		if at := unixTime(lastUsed(meta)); !at.IsZero() {
			stamp := at.UTC().Format(time.RFC3339)
			info.UpdatedAt = &stamp
		}
		out.Sessions = append(out.Sessions, info)
	}
	if end < len(metas) && end > start {
		next := metas[end-1].ID
		out.NextCursor = &next
	}
	return out, nil
}

// firstPrompt returns the first user message of a session that the replica
// holds, for a session whose saved record has no title yet.
func (sp *space) firstPrompt(id string) string {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	owner := sp.view.SessionsByID[id]
	if owner == nil || owner.AgentState == nil || owner.AgentState.Messages == nil {
		return ""
	}
	for _, m := range owner.AgentState.Messages.Messages() {
		if m.Role == conversation.RoleUser && strings.TrimSpace(m.Content) != "" {
			return sessionTitle(sessiondb.SessionMeta{HistoryTitle: m.Content})
		}
	}
	return ""
}

func lastUsed(meta sessiondb.SessionMeta) int64 {
	if meta.LastUsedAt > 0 {
		return meta.LastUsedAt
	}
	return meta.CreatedAt
}

func sessionTitle(meta sessiondb.SessionMeta) string {
	for _, title := range []string{meta.HistoryTitle, meta.FirstPrompt.String, meta.LastPrompt.String} {
		if title = strings.Join(strings.Fields(title), " "); title != "" {
			if runes := []rune(title); len(runes) > 120 {
				title = string(runes[:119]) + "…"
			}
			return title
		}
	}
	return ""
}

func (s *server) Prompt(ctx context.Context, req acp.PromptRequest) (acp.PromptResponse, error) {
	l, err := s.session(req.SessionId)
	if err != nil {
		return acp.PromptResponse{}, err
	}
	input, err := l.readPrompt(ctx, req.Prompt)
	if ctx.Err() != nil {
		return acp.PromptResponse{StopReason: acp.StopReasonCancelled}, nil
	}
	if err != nil {
		return acp.PromptResponse{}, err
	}
	if input.text == commandCompact {
		return l.compact(ctx)
	}
	t, err := l.prompt(ctx, input)
	if ctx.Err() != nil && t == nil {
		return acp.PromptResponse{StopReason: acp.StopReasonCancelled}, nil
	}
	if err != nil {
		return acp.PromptResponse{}, err
	}
	select {
	case reason := <-t.finished:
		return acp.PromptResponse{StopReason: reason}, nil
	case <-ctx.Done():
	case <-s.ctx.Done():
		return acp.PromptResponse{}, s.ctx.Err()
	}
	// The client cancelled the prompt. Stop the turn and report the end of
	// the turn when Crude has stopped it.
	l.cancel(s.ctx)
	timer := time.NewTimer(30 * time.Second)
	defer timer.Stop()
	select {
	case <-t.finished:
	case <-timer.C:
	case <-s.ctx.Done():
	}
	return acp.PromptResponse{StopReason: acp.StopReasonCancelled}, nil
}

// steeringMethod gives a session input for the turn that runs. It is an
// extension of the protocol that Crude offers in its answer to initialize.
const steeringMethod = "_session/steering"

// HandleExtensionMethod takes input for a running turn.
func (s *server) HandleExtensionMethod(ctx context.Context, method string, params json.RawMessage) (any, error) {
	if method != steeringMethod {
		return nil, acp.NewMethodNotFound(method)
	}
	var req struct {
		SessionID acp.SessionId      `json:"sessionId"`
		Prompt    []acp.ContentBlock `json:"prompt"`
		Meta      struct {
			Steering struct {
				// IdleBehavior "promptRequired" asks for no new turn when none runs.
				IdleBehavior string `json:"idleBehavior"`
			} `json:"steering"`
		} `json:"_meta"`
	}
	if err := json.Unmarshal(params, &req); err != nil {
		return nil, acp.NewInvalidParams(map[string]string{"error": err.Error()})
	}
	l, err := s.session(req.SessionID)
	if err != nil {
		return nil, err
	}
	input, err := l.readPrompt(ctx, req.Prompt)
	if err != nil {
		return nil, err
	}
	outcome := func(name string) (any, error) { return map[string]string{"outcome": name}, nil }
	l.sp.mu.Lock()
	defer l.sp.mu.Unlock()
	running := l.turn
	if running == nil && req.Meta.Steering.IdleBehavior == "promptRequired" {
		return outcome("promptRequired")
	}
	var target uint64
	if running != nil {
		target = running.target
	}
	t, err := l.submit(ctx, input)
	if err != nil {
		return nil, err
	}
	if running != nil && t.target == target {
		return outcome("injected")
	}
	return outcome("startedNewTurn")
}

func (s *server) Cancel(ctx context.Context, req acp.CancelNotification) error {
	l, err := s.session(req.SessionId)
	if err != nil {
		return nil
	}
	l.cancel(ctx)
	return nil
}

func (s *server) CloseSession(ctx context.Context, req acp.CloseSessionRequest) (acp.CloseSessionResponse, error) {
	l, err := s.session(req.SessionId)
	if err != nil {
		return acp.CloseSessionResponse{}, nil
	}
	l.cancel(ctx)
	s.mu.Lock()
	if s.sessions[l.id] == l {
		delete(s.sessions, l.id)
	}
	s.mu.Unlock()
	l.sp.mu.Lock()
	if l.sp.sessions[l.id] == l {
		delete(l.sp.sessions, l.id)
	}
	l.stop()
	l.sp.mu.Unlock()
	return acp.CloseSessionResponse{}, nil
}

// DeleteSession is not advertised: a Crude session is removed from Crude's
// history page, where the user can see what goes.
func (s *server) DeleteSession(context.Context, acp.DeleteSessionRequest) (acp.DeleteSessionResponse, error) {
	return acp.DeleteSessionResponse{}, acp.NewMethodNotFound("session/delete")
}

func (s *server) SetSessionMode(ctx context.Context, req acp.SetSessionModeRequest) (acp.SetSessionModeResponse, error) {
	l, err := s.session(req.SessionId)
	if err != nil {
		return acp.SetSessionModeResponse{}, err
	}
	return acp.SetSessionModeResponse{}, l.setMode(ctx, string(req.ModeId))
}

func (s *server) SetSessionConfigOption(ctx context.Context, req acp.SetSessionConfigOptionRequest) (acp.SetSessionConfigOptionResponse, error) {
	if req.ValueId == nil {
		return acp.SetSessionConfigOptionResponse{}, acp.NewInvalidParams(map[string]string{"error": "Crude has no option of this type."})
	}
	l, err := s.session(req.ValueId.SessionId)
	if err != nil {
		return acp.SetSessionConfigOptionResponse{}, err
	}
	value := string(req.ValueId.Value)
	switch string(req.ValueId.ConfigId) {
	case optionMode:
		err = l.setMode(ctx, value)
	case optionModel:
		err = l.setModel(ctx, value)
	default:
		err = acp.NewInvalidParams(map[string]string{"error": "Crude has no option with this ID."})
	}
	if err != nil {
		return acp.SetSessionConfigOptionResponse{}, err
	}
	options, _ := s.describe(ctx, l)
	return acp.SetSessionConfigOptionResponse{ConfigOptions: options}, nil
}

func initialValue(options []acp.InitialSessionConfigOption, id string) (string, bool) {
	for _, option := range options {
		if option.ValueId != nil && string(option.ValueId.ConfigId) == id {
			return string(option.ValueId.Value), true
		}
	}
	return "", false
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
