package core

import (
	"context"
	"errors"
	"fmt"
	"time"

	"crude/core/coreprotocol"
	"crude/core/internal/rpccall"
	"crude/core/shellaccess"
	"crude/internal/elevation"
	"crude/types/usertext"
	"crude/workspace/commandrun"
	"crude/workspace/terminalruntime"
)

// Only a registered application shell may send a human choice. Never trust
// a local/remote flag, agent identity or approval supplied to semantic control.
func (a *actor) prepareShellAccess(r coreprotocol.Request) func(context.Context) coreprotocol.Response {
	fail := func(err error) func(context.Context) coreprotocol.Response {
		return func(context.Context) coreprotocol.Response { return rpccall.Fault(r, "access_denied", err.Error()) }
	}
	var in coreprotocol.ShellAccessRequest
	if err := rpccall.DecodeRequest(r, &in); err != nil {
		return fail(err)
	}
	d := in.Decision
	a.runtime.mu.Lock()
	c := a.runtime.clients[r.Owner.ClientID]
	a.runtime.mu.Unlock()
	if c == nil || c.Owner != r.Owner || !a.validClient(c) {
		return fail(usertext.InputError("Reconnect this window before changing access."))
	}
	c.mu.Lock()
	local, registered := c.localHost, c.controlRegistered[a.id] && c.controlExternal[a.id] == nil
	c.mu.Unlock()
	if !registered {
		return fail(usertext.InputError("Change access from a Crude window."))
	}
	m := a.ws.ShellManager(d.AgentID)
	v := m.Rights()
	if d.Action != "terminal" && (m == nil || d.Owner == "" || d.Owner != v.Owner || d.Generation != v.Generation) {
		return fail(usertext.InputError("The agent changed. Check its current access."))
	}
	if v.Windows && !local && d.Action != "deny" && d.Action != "revoke" && (!v.Core || d.Account != "" || v.Account != "") {
		return fail(usertext.InputError(commandrun.RemoteUAC))
	}
	terminals, root := a.ws.Terminals, a.ws.RootPath
	return func(ctx context.Context) coreprotocol.Response {
		var info terminalruntime.Info
		var err error
		switch d.Action {
		case "grant":
			err = a.authorizeAgent(ctx, d.AgentID, m, v)
		case "revoke":
			if err = m.ChangeAccess(v.Generation, nil); err == nil {
				a.runtime.access.End()
			}
		case "approve", "deny":
			err = m.DecideAccess(d)
		case "terminal":
			info, err = a.newAccessTerminal(ctx, terminals, root, d.Account, nil)
		default:
			err = usertext.InputError("Choose a shell access action.")
		}
		if err != nil {
			return rpccall.Fault(r, "access_denied", err.Error())
		}
		return rpccall.Respond(r, info)
	}
}

func (a *actor) authorizeAgent(ctx context.Context, id string, m *commandrun.Manager, v commandrun.AccessView) error {
	if v.Core || v.Shell {
		return nil
	}
	g, err := a.runtime.access.Acquire(ctx)
	if err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		_ = g.Close()
		return err
	}
	if err = m.ChangeAccess(v.Generation, g); err != nil {
		return err
	}
	// Do not silently downgrade later commands on an unexpected disconnect.
	// Keep the failed grant fenced until a person clears it.
	go func() {
		select {
		case <-g.Done():
			if m.Rights().Lost {
				a.publishAccess(id, "")
			}
		case <-a.stop:
		}
	}()
	return nil
}

// A terminal opened by a person holds its lease until that PTY exits. A
// terminal started under an agent's existing grant shares its revocation.
type terminalGrant struct{ elevation.Grant }

func (g terminalGrant) Start(ctx context.Context, launch elevation.Launch) (elevation.Process, error) {
	p, err := g.Grant.Start(ctx, launch)
	if err != nil {
		return nil, err
	}
	return &terminalProcess{p, g.Grant}, nil
}

type terminalProcess struct {
	elevation.Process
	grant elevation.Grant
}

func (p *terminalProcess) Wait() (int, error) {
	code, err := p.Process.Wait()
	_ = p.grant.Close()
	return code, err
}
func (p *terminalProcess) Close() error { err := p.Process.Close(); _ = p.grant.Close(); return err }

func (a *actor) newAccessTerminal(ctx context.Context, t *terminalruntime.Service, root, account string, g elevation.Grant) (terminalruntime.Info, error) {
	if t == nil {
		return terminalruntime.Info{}, usertext.InputError("Open a terminal first.")
	}
	opts := terminalruntime.CreateOptions{CWD: root}
	if account == "" && elevation.Elevated() {
		return t.Create(opts)
	}
	own := g == nil
	if own {
		var grant elevation.Grant
		var err error
		if account == "" {
			grant, err = a.runtime.access.Acquire(ctx)
		} else {
			grant, err = shellaccess.Authorize(ctx, account)
		}
		if err != nil {
			return terminalruntime.Info{}, err
		}
		g = terminalGrant{grant}
	}
	info, err := t.CreateWithAccess(ctx, opts, account, g)
	if err != nil && own {
		_ = g.Close()
	}
	return info, err
}

func (a *actor) publishAccess(id, terminal string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = a.inspect(ctx, func() {
		a.changed([]string{id})
		if terminal != "" {
			a.broadcast(coreprotocol.Change{Terminals: []string{terminal}})
		}
	})
}

// Check this at gateway inspection, terminal admission and job execution.
// Running the whole core as administrator never authorizes a different login.
func permitsTerminal(m *commandrun.Manager, elevatedCore bool, account string) bool {
	return account == "" && elevatedCore || m.PermitsTerminal(account)
}

func (a *actor) startAccessTask(ctx context.Context, id, root string, m *commandrun.Manager, t *terminalruntime.Service, v commandrun.AccessView) (commandrun.Info, error) {
	return m.StartTask(ctx, "shell-access", "Request shell access", root, func(ctx context.Context, out commandrun.TaskOutput) error {
		var result string
		defer func() { a.publishAccess(id, result) }()
		current := m.Rights()
		if current.Owner != v.Owner || current.Generation != v.Generation {
			return usertext.InputError("The agent changed. Request access again.")
		}
		allowed := v.Core || v.Shell
		if v.Purpose != "shell" {
			allowed = permitsTerminal(m, v.Core, v.Account)
		}
		if !allowed {
			if err := m.AwaitAccess(ctx, v, func() { a.publishAccess(id, "") }); err != nil {
				return err
			}
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		switch v.Purpose {
		case "shell":
			if err := a.authorizeAgent(ctx, id, m, v); err != nil {
				return err
			}
			_, _ = fmt.Fprintln(out, "The agent shell has administrator or root rights.")
		case "use":
			if err := m.AllowTerminal(v.Generation, v.Account); err != nil {
				return err
			}
			_, _ = fmt.Fprintf(out, "Access granted. Request terminal.control for %s. No previous input was sent.\n", v.Terminal)
		case "terminal":
			grant, gen := m.Access()
			if gen != v.Generation {
				return usertext.InputError("The access decision changed. Request the terminal again.")
			}
			if v.Account != "" {
				grant = nil
			}
			info, err := a.newAccessTerminal(ctx, t, root, v.Account, grant)
			if err != nil {
				return err
			}
			if !allowed {
				err = m.AllowTerminal(gen, v.Account)
			}
			if err != nil || ctx.Err() != nil {
				t.Close(info.ID)
				return errors.Join(err, ctx.Err())
			}
			result = info.ID
			_, _ = fmt.Fprintf(out, "Terminal %s started. Use terminal.control to acquire input.\n", info.ID)
		}
		return nil
	})
}
