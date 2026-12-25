package core

import (
	"context"
	"sync"
	"time"

	"crude/core/internal/topiclog"

	"crude/agent/collaboration"
	"crude/core/coreprotocol"
	"crude/core/corewire"
	"crude/workspace"
)

var workspaceStateTopics = [...]string{coreprotocol.TopicStatus, coreprotocol.TopicSettings, coreprotocol.TopicLSP, coreprotocol.TopicTerminalInventory, coreprotocol.TopicRegistry, coreprotocol.TopicGit, coreprotocol.TopicBoard, coreprotocol.TopicPresence}

var stateTopicReadTimeout = 30 * time.Second

// A state slot has one latest immutable publication and one conflated pending
// derivation. Each family has its own joined worker: a slow Git read can never
// delay a status update, registry, terminal inventory or command.
type stateSlot struct {
	mu        sync.Mutex
	wanted    uint64
	published uint64
	changed   chan struct{}
	pending   func(context.Context) coreprotocol.WorkspaceState
	wake      chan struct{}
	hub       topiclog.Log
}

type workspaceStates struct {
	slots map[string]*stateSlot // immutable after actor construction
	wg    sync.WaitGroup
}

func (a *actor) startStateTopics() {
	// Zero is reserved for a fresh subscriber; an empty log still has an exact
	// resume boundary, without a fabricated publication or a reset on reconnect.
	a.topic.hub = topiclog.At(1)
	a.states.slots = make(map[string]*stateSlot, len(workspaceStateTopics))
	for _, topic := range workspaceStateTopics {
		slot := &stateSlot{wake: make(chan struct{}, 1), hub: topiclog.LatestState(corewire.MaxMessage)}
		a.states.slots[topic] = slot
		a.states.wg.Go(func() {
			for {
				select {
				case <-a.ctx.Done():
					return
				case <-slot.wake:
				}
				slot.mu.Lock()
				run, gen := slot.pending, slot.wanted
				slot.pending = nil
				slot.mu.Unlock()
				if run == nil {
					continue
				}
				var value coreprotocol.WorkspaceState
				if topic == coreprotocol.TopicGit {
					value = run(a.ctx)
				} else {
					ctx, cancel := context.WithTimeout(a.ctx, stateTopicReadTimeout)
					value = run(ctx)
					cancel()
				}
				body, err := coreprotocol.Marshal(&value)
				if err != nil {
					failure := stateFailure("state_encode_failed", err)
					body, _ = coreprotocol.Marshal(&failure)
				}
				slot.mu.Lock()
				if gen == slot.wanted && a.ctx.Err() == nil {
					slot.hub.Publish(body)
					slot.published = gen
					// Generation completion is independent of byte deduplication.
					if slot.changed != nil {
						close(slot.changed)
						slot.changed = nil
					}
				}
				slot.mu.Unlock()
				if err != nil {
					a.ws.Logger.Warn("CORE", "state_encode_failed", "error", err.Error())
				}
			}
		})
	}
	if board := a.ws.Collaboration; board != nil {
		changed, unsubscribe := board.Subscribe()
		a.states.wg.Go(func() {
			defer unsubscribe()
			for {
				select {
				case <-a.ctx.Done():
					return
				case _, ok := <-changed:
					if !ok {
						return
					}
					if a.inspect(a.ctx, func() {
						a.queueState(coreprotocol.TopicBoard)
						a.queueState(coreprotocol.TopicRegistry)
					}) != nil {
						return
					}
				}
			}
		})
	}
}

func (a *actor) queueState(topic string) {
	slot := a.states.slots[topic]
	if slot == nil {
		return
	}
	var run func(context.Context) coreprotocol.WorkspaceState
	switch topic {
	case coreprotocol.TopicStatus:
		var value coreprotocol.StatusSnapshot
		if status := a.ws.Status; status != nil {
			value = coreprotocol.StatusSnapshot{Version: status.Version(), Agents: status.Agents(), Issues: status.Issues()}
			value.AddNotices(status.LatestNotices())
		}
		value.Update = a.runtime.updateStatus()
		run = func(context.Context) coreprotocol.WorkspaceState { return coreprotocol.WorkspaceState{Status: &value} }
	case coreprotocol.TopicSettings:
		value, defaults := a.captureSettings()
		manager := a.ws.TermMgr
		run = func(context.Context) coreprotocol.WorkspaceState {
			observed := value
			observeSettingsShells(&observed, manager)
			return coreprotocol.WorkspaceState{Settings: &observed, AgentDefaults: &defaults}
		}
	case coreprotocol.TopicLSP:
		manager := a.ws.LSPMgr
		run = func(context.Context) coreprotocol.WorkspaceState {
			value := lspSnapshot(manager)
			return coreprotocol.WorkspaceState{LSP: &value}
		}
	case coreprotocol.TopicTerminalInventory:
		infos := coreprotocol.TerminalInfos(a.ws.TermMgr.List())
		run = func(context.Context) coreprotocol.WorkspaceState {
			return coreprotocol.WorkspaceState{Terminals: &infos}
		}
	case coreprotocol.TopicRegistry:
		read := a.ws.SessionRegistryReader()
		run = func(ctx context.Context) coreprotocol.WorkspaceState {
			metas, err := read(ctx)
			if err != nil {
				return stateFailure("session_registry_failed", err)
			}
			value := coreprotocol.SessionRegistry(metas)
			return coreprotocol.WorkspaceState{Registry: &value}
		}
	case coreprotocol.TopicGit:
		git := a.ws.Git
		run = func(ctx context.Context) coreprotocol.WorkspaceState {
			value := coreprotocol.GitSnapshotResult{}
			if git != nil {
				// A queued read is not a failed read. The actor can stop it
				// while it waits; the read deadline starts inside the lane.
				snapshot, err := git.SnapshotWithReadTimeout(ctx, stateTopicReadTimeout)
				if err != nil {
					return stateFailure("git_failed", err)
				}
				value.Snapshot = snapshot
			}
			return coreprotocol.WorkspaceState{Git: &value}
		}
	case coreprotocol.TopicPresence:
		value := electPresence(a.presence)
		run = func(context.Context) coreprotocol.WorkspaceState {
			return coreprotocol.WorkspaceState{Presence: &value}
		}
	case coreprotocol.TopicBoard:
		board := a.ws.Collaboration
		run = func(ctx context.Context) coreprotocol.WorkspaceState {
			if board == nil {
				return coreprotocol.WorkspaceState{Board: &coreprotocol.BoardSnapshotResult{}}
			}
			page, err := board.Page(ctx, collaboration.PageQuery{Limit: collaboration.DefaultPageLimit})
			if err != nil {
				return stateFailure("board_failed", err)
			}
			agents, err := board.ListAgents(ctx, collaboration.AgentQuery{IncludeClosed: true, Limit: collaboration.MaxAgentLimit})
			if err != nil {
				return stateFailure("board_failed", err)
			}
			unread, err := board.HumanUnread(ctx)
			if err != nil {
				return stateFailure("board_failed", err)
			}
			value := workspace.BoardSnapshot{WorkspaceID: board.WorkspaceID(), Page: page, Unread: unread}
			for _, agent := range agents {
				value.Participants = append(value.Participants, workspace.BoardParticipant{Agent: agent})
			}
			return coreprotocol.WorkspaceState{Board: &coreprotocol.BoardSnapshotResult{Snapshot: value}}
		}
	default:
		return
	}
	slot.mu.Lock()
	slot.wanted++
	slot.pending = run
	slot.mu.Unlock()
	select {
	case slot.wake <- struct{}{}:
	default:
	}
}

func stateFailure(code string, err error) coreprotocol.WorkspaceState {
	return coreprotocol.WorkspaceState{Fault: &coreprotocol.Fault{Code: code, Message: err.Error()}}
}

func (c *Connection) serveStateTopic(ctx context.Context, s corewire.Stream, reader *corewire.Reader, open coreprotocol.Open) {
	c.mu.Lock()
	a := c.attached[open.WorkspaceID]
	c.mu.Unlock()
	if a == nil {
		return
	}
	slot := a.states.slots[open.Topic]
	if slot == nil {
		return
	}
	ctx, release := c.claimTopic(ctx, open.WorkspaceID+"/"+open.Topic, func() { _ = s.Close() })
	defer release()
	stop := context.AfterFunc(ctx, func() { _ = s.Close() })
	defer stop()
	done := s.Done()
	var required uint64
	if err := a.inspect(ctx, func() {
		slot.mu.Lock()
		idle := slot.wanted == slot.published
		slot.mu.Unlock()
		current, _ := slot.hub.Latest()
		// Settings opens/resets are explicit observation boundaries. Reuse any
		// already scheduled derivation; do not start a second polling path.
		if idle && (current.Body == nil || open.Topic == coreprotocol.TopicSettings) {
			a.queueState(open.Topic)
		}
		slot.mu.Lock()
		required = slot.wanted
		slot.mu.Unlock()
	}); err != nil {
		return
	}
	// A reset subscribed after a command must not acknowledge an old snapshot
	// merely because its replacement is still deriving. Keep one publication
	// owner off the actor, and await the source boundary captured above.
	for {
		slot.mu.Lock()
		if slot.published >= required {
			slot.mu.Unlock()
			break
		}
		if slot.changed == nil {
			slot.changed = make(chan struct{})
		}
		changed := slot.changed
		slot.mu.Unlock()
		select {
		case <-changed:
		case <-done:
			return
		case <-ctx.Done():
			return
		case <-a.stop:
			return
		case <-c.done:
			return
		}
	}
	var since uint64
	for {
		entry, wake := slot.hub.Latest()
		if entry.Body == nil || entry.Sequence == since {
			select {
			case <-wake:
				continue
			case <-done:
				return
			case <-ctx.Done():
				return
			case <-a.stop:
				return
			case <-c.done:
				return
			}
		}
		m := corewire.NewMessage()
		m.B, _ = (&coreprotocol.TopicHeader{Seq: entry.Sequence, Reset: true}).MarshalMsg(m.B)
		m.B = append(m.B, entry.Body...)
		err := m.Send(s)
		m.Release()
		if err != nil {
			return
		}
		observeTopicSent(ctx, entry.Sequence, "latest_state")
		body, err := reader.Next()
		if err != nil {
			return
		}
		var ack coreprotocol.TopicAck
		if coreprotocol.Decode(body, &ack) != nil || ack.Seq != entry.Sequence {
			return
		}
		observeTopicAck(ctx, ack.Seq, ack.DisplayIntervalNS)
		since = entry.Sequence
		display := clampDisplay(ack.DisplayIntervalNS)
		_, rtt := c.Carrier()
		interval := max(display, min(rtt/2, 250*time.Millisecond))
		timer := time.NewTimer(interval)
		select {
		case <-timer.C:
		case <-done:
			timer.Stop()
			return
		case <-ctx.Done():
			timer.Stop()
			return
		case <-a.stop:
			timer.Stop()
			return
		}
	}
}
