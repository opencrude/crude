package core

import (
	"context"
	"errors"
	"time"

	"crude/core/coreprotocol"
	"crude/core/internal/rpccall"
	"crude/workspace/docsave"
)

// The original request identifies a refusal, never an elevation grant. Only
// the same local attachment can exchange it for one OS confirmation.
type savePermission struct {
	workspace, method, digest string
	expires                   time.Time
}

func (c *Connection) saveResponse(r coreprotocol.Request, prior string, err error, result coreprotocol.Response) coreprotocol.Response {
	var denied *docsave.PermissionError
	if c == nil || prior != "" || r.JSON || !errors.As(err, &denied) {
		return result
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.localHost {
		return rpccall.Fault(r, coreprotocol.FaultSavePermission, "Open this file in Crude on the host. Review the changes and save there.")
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
	return rpccall.Fault(r, coreprotocol.FaultSavePermission, "This file needs administrator access.")
}

func (c *Connection) withSavePermission(r coreprotocol.Request, prior string, run func(context.Context) coreprotocol.Response) func(context.Context) coreprotocol.Response {
	if prior == "" {
		return run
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
			return rpccall.Fault(r, "permission_expired", "Save the file again to request access.")
		}
		authorized, closeHelper, err := docsave.Authorize(ctx, p.digest)
		if err != nil {
			return rpccall.Fault(r, "permission_refused", "Crude could not get administrator access. Your changes are still open.")
		}
		defer closeHelper()
		return run(authorized)
	}
}
