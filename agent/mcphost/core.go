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

	mu     sync.Mutex
	client *coreclient.Client
	spaces map[string]string // workspace ID by root
	used   time.Time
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
	l.client, l.spaces = client, map[string]string{}
	return client, nil
}

// attach makes the workspace of root live on the link.
func (l *coreLink) attach(ctx context.Context, root string) (*coreclient.Client, string, error) {
	client, err := l.conn(ctx)
	if err != nil {
		return nil, "", err
	}
	l.mu.Lock()
	id, ok := l.spaces[root]
	l.mu.Unlock()
	if ok {
		return client, id, nil
	}
	var attached coreprotocol.AttachResult
	if err := client.Call(ctx, "", coreprotocol.Attach, &coreprotocol.AttachRequest{Root: root, Entry: coreprotocol.EntryIntent{Explicit: true}}, &attached); err != nil {
		return nil, "", err
	}
	l.mu.Lock()
	if l.client == client {
		l.spaces[root] = attached.WorkspaceID
	}
	l.mu.Unlock()
	return client, attached.WorkspaceID, nil
}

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

func (l *coreLink) close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.client != nil {
		_ = l.client.Close()
		l.client, l.spaces = nil, nil
	}
}

var errSessionMissing = errors.New("the saved session is gone")
