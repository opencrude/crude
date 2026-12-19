package acpserver

import (
	"context"
	"errors"
	"sync"

	"crude/core/coreclient"
	"crude/core/coreprotocol"
)

// space is one attached Crude workspace and its read replica. The core
// publishes every change on the workspace topic; apply installs it and then
// lets each ACP session in this workspace send what changed.
type space struct {
	srv  *server
	id   string
	root string

	mu       sync.Mutex
	view     *coreclient.WorkspaceView
	sessions map[string]*live // by Crude session ID
	changed  chan struct{}    // closed and replaced after each applied change
	sub      *coreclient.Subscription
}

func (s *server) attach(ctx context.Context, root string) (*space, error) {
	s.mu.Lock()
	if sp := s.spaces[root]; sp != nil {
		s.mu.Unlock()
		return sp, nil
	}
	s.mu.Unlock()
	var attached coreprotocol.AttachResult
	if err := s.client.Call(ctx, "", coreprotocol.Attach, &coreprotocol.AttachRequest{Root: root, Entry: coreprotocol.EntryIntent{Explicit: true}}, &attached); err != nil {
		return nil, err
	}
	// Install the snapshot after the logger is in place: new agent states
	// keep the view's logger.
	view, err := coreclient.NewWorkspaceView(s.client, coreprotocol.WorkspaceSnapshot{ID: attached.View.ID, Root: attached.View.Root})
	if err != nil {
		return nil, err
	}
	view.Logger = quietLogger{}
	if err := view.InstallSnapshot(attached.View); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if sp := s.spaces[root]; sp != nil {
		return sp, nil
	}
	sp := &space{srv: s, id: attached.WorkspaceID, root: root, view: view, sessions: map[string]*live{}, changed: make(chan struct{})}
	sp.sub = s.client.Subscribe(s.ctx, sp.id, coreprotocol.TopicWorkspace, "", sp.receive)
	s.spaces[root] = sp
	return sp, nil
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
	for _, l := range sp.sessions {
		l.sync()
	}
	close(sp.changed)
	sp.changed = make(chan struct{})
	return nil
}

// wait returns when fn reports true under the replica lock, or when ctx ends.
func (sp *space) wait(ctx context.Context, fn func() bool) error {
	for {
		sp.mu.Lock()
		ok := fn()
		changed := sp.changed
		sp.mu.Unlock()
		if ok {
			return nil
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return ctx.Err()
		case <-sp.srv.client.Done():
			return errors.New("the connection to Crude ended")
		}
	}
}

func (sp *space) call(ctx context.Context, method string, in coreprotocol.Value, out coreprotocol.Target) error {
	return sp.srv.client.Call(ctx, sp.id, method, in, out)
}

// quietLogger drops replica diagnostics: standard output belongs to ACP and
// the core keeps its own log.
type quietLogger struct{}

func (quietLogger) Info(string, string, ...any)  {}
func (quietLogger) Warn(string, string, ...any)  {}
func (quietLogger) Error(string, string, ...any) {}
func (quietLogger) Debug(string, string, ...any) {}
