package harness

import (
	"context"
	"strings"
	"weak"

	acp "github.com/coder/acp-go-sdk"

	"crude/agent/turnloop"
	"crude/types/usertext"
)

// The session owner can outlive a reaped ACP process. Never start, resume or
// pick a different process to run a command that the old session advertised.
func (r *Runner) programCompactor(proc *process, route *sessionRoute, account, session, agent, address string) turnloop.ProgramCompactor {
	program, opened := weak.Make(proc), weak.Make(route)
	resolve := func() (*process, *sessionRoute, string) {
		p, s := program.Value(), opened.Value()
		if p != nil && s != nil && p.alive() && p.client.find(s.id) == s {
			for _, cmd := range s.sessionCommands() {
				if strings.EqualFold(cmd.Name, "compact") {
					return p, s, "/" + cmd.Name
				}
			}
		}
		return nil, nil, ""
	}
	return turnloop.ProgramCompactor{AccountID: account, Available: func() bool { _, _, cmd := resolve(); return cmd != "" }, Run: func(ctx context.Context) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		p, s, command := resolve()
		if command == "" {
			return usertext.InputError("This agent no longer offers /compact. Check its commands.")
		}
		if s.current() != nil {
			return usertext.InputError("The agent is still working. Wait for its reply.")
		}
		// Reserve only this process, under the same lock as the idle reaper.
		r.Pool.mu.Lock()
		if r.Pool.shut || r.Pool.procs[p.key] != p {
			r.Pool.mu.Unlock()
			return usertext.InputError("The agent disconnected. Check its connection.")
		}
		p.acquire()
		r.Pool.mu.Unlock()
		defer p.release()
		// With no turn sink or live tool link the command cannot act as the
		// previous user, answer a permission question, or start project work.
		s.mu.Lock()
		s.compactStatus = ""
		s.mu.Unlock()
		result, _, _ := r.prompt(ctx, p, s.id, &turnloop.ExternalTurn{}, []acp.ContentBlock{acp.TextBlock(command)})
		s.mu.Lock()
		status := s.compactStatus
		s.mu.Unlock()
		if result.cancelled {
			return context.Canceled
		}
		if status == acp.CompactionStatusFailed || status == acp.CompactionStatusCancelled || result.err != nil || result.response.StopReason != acp.StopReasonEndTurn {
			return usertext.InputError("The agent could not compact its context. Check its connection.")
		}
		if p.init.AgentCapabilities.SessionCapabilities.SystemPrompt == nil {
			s.setInstructed(false)
			if b, ok := r.Bindings.Get(session, agent, address); ok && b.Session == string(s.id) && b.Instructed {
				b.Instructed = false
				if err := r.Bindings.Put(session, agent, b); err != nil {
					return err
				}
			}
		}
		if status != acp.CompactionStatusCompleted {
			return usertext.InputError("The agent did not confirm compaction. Check its context before you try again.")
		}
		return nil
	}}
}
