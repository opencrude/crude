package mcphost

import (
	"context"
	"errors"
	"sync"
	"time"

	"crude/core/coreclient"
	"crude/core/coreprotocol"
	"crude/workspace"
)

// coreLink is the host's own connection to the Crude core. It starts and
// opens the sessions of MCP clients like any other shell does, so that a
// driven session is an ordinary Crude session: it shows in Crude's windows,
// keeps its history and uses Crude's accounts, tools and approvals.
type coreLink struct {
	dial func(ctx context.Context, id string) (*coreclient.Client, error)
	// changed runs after each change of an attached workspace, with the
	// workspace's lock held: it may read the view but must not call the
	// link.
	changed func(*space)

	mu     sync.Mutex
	client *coreclient.Client
	spaces map[string]*space // by root
	used   time.Time
}

// space is one attached workspace and its read replica. The core publishes
// each change on the workspace topic; the host reads the decisions that
// driven agents wait for from it.
type space struct {
	link *coreLink
	id   string
	root string

	mu   sync.Mutex
	view *coreclient.WorkspaceView
	sub  *coreclient.Subscription
}

// coreIdle is how long the link stays open with no MCP client, so that the
// core can stop when nothing else uses it.
const coreIdle = 2 * time.Minute

func (l *coreLink) conn(ctx context.Context) (*coreclient.Client, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.used = time.Now()
	if l.client != nil {
		select {
		case <-l.client.Done():
			l.client, l.spaces = nil, nil
		default:
			return l.client, nil
		}
	}
	if l.dial == nil {
		return nil, errors.New("this process cannot reach the Crude core")
	}
	client, err := l.dial(ctx, "mcp-host")
	if err != nil {
		return nil, err
	}
	l.client, l.spaces = client, map[string]*space{}
	return client, nil
}

// attach makes the workspace of root live on the link, with a read replica.
func (l *coreLink) attach(ctx context.Context, root string) (*coreclient.Client, string, error) {
	client, err := l.conn(ctx)
	if err != nil {
		return nil, "", err
	}
	l.mu.Lock()
	sp := l.spaces[root]
	l.mu.Unlock()
	if sp != nil {
		return client, sp.id, nil
	}
	var attached coreprotocol.AttachResult
	if err := client.Call(ctx, "", coreprotocol.Attach, &coreprotocol.AttachRequest{Root: root, Entry: coreprotocol.EntryIntent{Explicit: true}}, &attached); err != nil {
		return nil, "", err
	}
	view, err := coreclient.NewWorkspaceView(client, coreprotocol.WorkspaceSnapshot{ID: attached.View.ID, Root: attached.View.Root})
	if err != nil {
		return nil, "", err
	}
	view.Logger = quietLogger{}
	if err := view.InstallSnapshot(attached.View); err != nil {
		return nil, "", err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.client != client {
		return client, attached.WorkspaceID, nil
	}
	if sp := l.spaces[root]; sp != nil {
		return client, sp.id, nil
	}
	sp = &space{link: l, id: attached.WorkspaceID, root: root, view: view}
	sp.sub = client.Subscribe(context.Background(), sp.id, coreprotocol.TopicWorkspace, "", sp.receive)
	l.spaces[root] = sp
	return client, sp.id, nil
}

func (sp *space) receive(header coreprotocol.TopicHeader, body []byte) error {
	var update coreprotocol.WorkspaceUpdate
	if err := coreprotocol.Decode(body, &update); err != nil {
		return coreclient.ErrTopicReset
	}
	sp.mu.Lock()
	defer sp.mu.Unlock()
	var err error
	switch {
	case header.Reset != (update.Snapshot != nil):
		err = coreclient.ErrResync
	case update.Snapshot != nil:
		err = sp.view.InstallPublicationSnapshot(*update.Snapshot, false)
	default:
		_, err = sp.view.ApplyPublication(update)
	}
	if err != nil {
		if errors.Is(err, coreclient.ErrResync) {
			return coreclient.ErrTopicReset
		}
		return err
	}
	if sp.link.changed != nil {
		sp.link.changed(sp)
	}
	return nil
}

// decide answers one pending decision of an agent, as a shell does when the
// person answers it.
func (l *coreLink) decide(ctx context.Context, root string, decision *coreprotocol.DecisionRequest) error {
	client, space, err := l.attach(ctx, root)
	if err != nil {
		return err
	}
	var result coreprotocol.DecisionResult
	return client.Call(ctx, space, coreprotocol.Decide, decision, &result)
}

// quietLogger drops replica diagnostics; the core keeps its own log.
type quietLogger struct{}

func (quietLogger) Info(string, string, ...any)  {}
func (quietLogger) Warn(string, string, ...any)  {}
func (quietLogger) Error(string, string, ...any) {}
func (quietLogger) Debug(string, string, ...any) {}

// start opens the saved session id, or starts a new session whose main
// agent uses account and model when id is empty. It returns the session and
// its main agent.
func (l *coreLink) start(ctx context.Context, root, account, model, id string) (string, string, error) {
	client, space, err := l.attach(ctx, root)
	if err != nil {
		return "", "", err
	}
	method, request := coreprotocol.NewSession, &coreprotocol.InvocationSessionRequest{Selection: workspace.InvocationSelection{AccountID: account, Model: model}}
	if id != "" {
		method, request = coreprotocol.OpenSession, &coreprotocol.InvocationSessionRequest{SessionID: id}
	}
	var result workspace.NewSessionResult
	if err := client.Call(ctx, space, method, request, &result); err != nil {
		return "", "", err
	}
	switch {
	case result.Missing:
		return "", "", errSessionMissing
	case result.Busy:
		return "", "", errors.New("the core is busy with this folder; try again in a moment")
	case result.Error != "":
		return "", "", errors.New(result.Error)
	case result.SessionID == "" || result.OrchID == "":
		return "", "", errors.New("the core did not start a session")
	}
	return result.SessionID, result.OrchID, nil
}

// closeIdle closes the link when no client used it for coreIdle.
func (l *coreLink) closeIdle(busy bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if busy {
		l.used = time.Now()
		return
	}
	if l.client != nil && time.Since(l.used) > coreIdle {
		_ = l.client.Close()
		l.client, l.spaces = nil, nil
	}
}

func (l *coreLink) close() { l.closeNow() }

// closeNow closes the link and reports whether it was open.
func (l *coreLink) closeNow() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.client == nil {
		return false
	}
	_ = l.client.Close()
	l.client, l.spaces = nil, nil
	return true
}

var errSessionMissing = errors.New("the saved session is gone")
