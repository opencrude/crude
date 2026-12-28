package core

import (
	"context"
	"crude/types/usertext"
	"errors"
	"io"
	"time"

	"crude/core/coreprotocol"
	"crude/core/internal/rpccall"
	"crude/internal/elevation"
	"crude/workspace/docsave"
)

// The original request identifies a refusal, never an elevation grant. Only
// the same local attachment can exchange it for one OS confirmation.
type savePermission struct {
	workspace, method, digest string
	expires                   time.Time
}

// saveElevation is administrator access that the user approved in one
// window. Like a sudo timestamp, it serves that window's later manual saves
// until it is idle for docsave.SessionIdle or the window detaches.
type saveElevation struct {
	session *docsave.Session
	owner   coreprotocol.Owner
}

func (c *Connection) saveResponse(r coreprotocol.Request, prior string, err error, result coreprotocol.Response) coreprotocol.Response {
	var denied *docsave.PermissionError
	if c == nil || prior != "" || r.JSON || !errors.As(err, &denied) {
		return result
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.localHost {
		return rpccall.FaultOf(r, coreprotocol.FaultSavePermission, usertext.InputError("Open this file in Crude on the host. Review the changes and save there."))
	}
	if c.savePermissions == nil {
		c.savePermissions = make(map[string]savePermission)
	}
	now := time.Now()
	for id, entry := range c.savePermissions {
		if !entry.expires.After(now) {
			delete(c.savePermissions, id)
		}
	}
	if len(c.savePermissions) >= 32 {
		return result
	}
	c.savePermissions[r.ID] = savePermission{r.WorkspaceID, r.Method, denied.Digest, now.Add(5 * time.Minute)}
	return rpccall.FaultOf(r, coreprotocol.FaultSavePermission, usertext.InputError("This file needs administrator access."))
}

// withSavePermission runs a save. manual marks a user's own save from this
// window: only such a save can use or request administrator access. A retry
// with an approved refusal asks the OS once; later manual saves of the same
// window use that access when the OS refuses their ordinary write.
func (c *Connection) withSavePermission(r coreprotocol.Request, prior string, manual bool, run func(context.Context) coreprotocol.Response) func(context.Context) coreprotocol.Response {
	if prior == "" {
		if c == nil || !manual || r.JSON {
			return run
		}
		return func(ctx context.Context) coreprotocol.Response {
			if session := c.activeElevation(r.Owner); session != nil {
				ctx = session.Context(ctx)
			}
			return run(ctx)
		}
	}
	return func(ctx context.Context) coreprotocol.Response {
		c.mu.Lock()
		p, ok := c.savePermissions[prior]
		valid := ok && c.localHost && c.Owner == r.Owner && p.workspace == r.WorkspaceID && p.method == r.Method && time.Now().Before(p.expires)
		if valid {
			delete(c.savePermissions, prior)
		}
		c.mu.Unlock()
		if !valid {
			return rpccall.FaultOf(r, "permission_expired", usertext.InputError("Save the file again to request access."))
		}
		session, err := docsave.Authorize(ctx, p.digest, c.runtime.runSaveHelper)
		if err != nil {
			return rpccall.FaultOf(r, "permission_refused", usertext.InputError("Crude could not get administrator access. Your changes are still open."))
		}
		c.keepElevation(session, r.Owner)
		return run(session.Approved(ctx))
	}
}

// runSaveHelper runs the protected-save helper with the shared administrator
// approval, so a window that asks to save does not repeat the system prompt.
// It returns when the helper stops.
func (r *Runtime) runSaveHelper(ctx context.Context, exe string, args []string) error {
	lease, err := r.access.Acquire(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = lease.Close() }()
	helper, err := lease.Start(ctx, elevation.Launch{Path: exe, Args: args})
	if err != nil {
		return err
	}
	defer context.AfterFunc(ctx, func() { _ = helper.Close() })()
	_, _ = io.Copy(io.Discard, helper)
	_, err = helper.Wait()
	return err
}

// activeElevation is the window's approved access, while its helper runs and
// the same owner asks from the local host.
func (c *Connection) activeElevation(owner coreprotocol.Owner) *docsave.Session {
	c.mu.Lock()
	defer c.mu.Unlock()
	e := c.elevation
	if e == nil || !c.localHost || e.owner != owner || c.Owner != owner || !e.session.Active() {
		return nil
	}
	return e.session
}

// keepElevation replaces the window's access. The connection's end closes it,
// so the elevated helper never outlives the window.
func (c *Connection) keepElevation(session *docsave.Session, owner coreprotocol.Owner) {
	c.mu.Lock()
	previous := c.elevation
	c.elevation = &saveElevation{session: session, owner: owner}
	c.mu.Unlock()
	if previous != nil {
		previous.session.Close()
	}
	if c.ctx != nil {
		context.AfterFunc(c.ctx, session.Close)
	}
}
