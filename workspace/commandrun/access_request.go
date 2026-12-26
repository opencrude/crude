package commandrun

import (
	"context"
	"crypto/rand"
	"runtime"

	"crude/internal/elevation"
	"crude/types/usertext"
)

// RemoteUAC explains a Windows host limitation to shells and agents.
const RemoteUAC = "Windows UAC cannot approve access from a remote window. Request access on the Windows computer."

// AccessView contains no authority. The opaque owner and generation fence
// decisions across agent replacement, revocation and concurrent windows.
type AccessView struct {
	Owner                                 string
	Generation                            uint64
	Core, Windows, Shell, Terminals, Lost bool
	Pending, Purpose, Account, Terminal   string
}

// AccessDecision is a person's response, not an agent-control argument.
type AccessDecision struct {
	AgentID, Owner, Action, Pending, Account string
	Generation                               uint64
}

type accessPrompt struct {
	view     AccessView
	decision chan bool
}

// Rights projects immutable host facts and one outstanding human decision.
func (m *Manager) Rights() AccessView {
	v := AccessView{Core: elevation.Elevated(), Windows: runtime.GOOS == "windows"}
	if m == nil {
		return v
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closing {
		return v
	}
	if m.rightsOwner == "" {
		m.rightsOwner = rand.Text()
	}
	v.Owner, v.Generation = m.rightsOwner, m.rightsGeneration
	v.Shell, v.Terminals = m.grant != nil, len(m.accessAccounts) > 0
	if m.grant != nil {
		select {
		case <-m.grant.Done():
			v.Lost = true
		default:
		}
	}
	if p := m.accessPrompt; p != nil {
		v.Pending, v.Purpose, v.Account, v.Terminal = p.view.Pending, p.view.Purpose, p.view.Account, p.view.Terminal
	}
	return v
}

// PermitsTerminal checks the agent, not the shell that currently holds a lease.
// A shell grant applies only to the same account. Each named login requires
// its own human decision, even if the caller has administrator rights.
func (m *Manager) PermitsTerminal(account string) bool {
	if m == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closing {
		return false
	}
	if account == "" && m.grant != nil {
		select {
		case <-m.grant.Done():
			return false
		default:
			return true
		}
	}
	return m.accessAccounts[account]
}

// AllowTerminal grants use of terminals for the named identity, not a shell
// upgrade. The empty account denotes administrator terminals only.
func (m *Manager) AllowTerminal(expected uint64, account string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closing || expected != m.rightsGeneration {
		return usertext.InputError("The agent changed. Request terminal access again.")
	}
	if m.accessAccounts == nil {
		m.accessAccounts = make(map[string]bool)
	}
	m.accessAccounts[account] = true
	m.rightsGeneration++
	return nil
}

// AwaitAccess waits in a tracked background job, never in the agent turn.
func (m *Manager) AwaitAccess(ctx context.Context, v AccessView, changed func()) error {
	p := &accessPrompt{view: v, decision: make(chan bool, 1)}
	p.view.Pending = rand.Text()
	m.mu.Lock()
	if m.closing || m.rightsGeneration != v.Generation || m.rightsOwner != v.Owner || m.accessPrompt != nil {
		m.mu.Unlock()
		return usertext.InputError("The access request changed. Check the agent.")
	}
	m.accessPrompt = p
	m.mu.Unlock()
	changed()
	defer func() {
		m.mu.Lock()
		if m.accessPrompt == p {
			m.accessPrompt = nil
		}
		m.mu.Unlock()
		changed()
	}()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case ok := <-p.decision:
		if !ok {
			return usertext.InputError("The user declined shell access.")
		}
		return ctx.Err()
	}
}

// DecideAccess consumes one exact outstanding request. No remembered
// command prefix, Full Access or Auto Review participates in this decision.
func (m *Manager) DecideAccess(d AccessDecision) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.accessPrompt
	if m.closing || p == nil || d.Pending != p.view.Pending || d.Owner != m.rightsOwner || d.Generation != m.rightsGeneration || d.Generation != p.view.Generation {
		return usertext.InputError("This access request has ended.")
	}
	m.accessPrompt = nil
	p.decision <- d.Action == "approve"
	return nil
}
