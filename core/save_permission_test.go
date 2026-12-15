package core

import (
	"context"
	"testing"

	"crude/core/coreprotocol"
	"crude/workspace/docsave"
)

func TestProtectedSaveDoesNotTransferPermission(t *testing.T) {
	owner := coreprotocol.Owner{ClientID: "window", Epoch: 1}
	r := coreprotocol.Request{Owner: owner, WorkspaceID: "project", ID: "denied", Method: coreprotocol.DocumentSave}
	local := &Connection{Owner: owner, localHost: true}
	other := &Connection{Owner: owner, localHost: true}
	remote := &Connection{Owner: owner}
	denied := &docsave.PermissionError{Digest: "invalid"}
	for _, c := range []*Connection{local, remote} {
		result := c.saveResponse(r, "", denied, coreprotocol.Response{})
		if result.Error == nil || result.Error.Code != coreprotocol.FaultSavePermission {
			t.Fatal("missing access decision")
		}
	}
	if len(remote.savePermissions) != 0 {
		t.Fatal("remote session received a local permission retry")
	}
	retry := func(c *Connection, r coreprotocol.Request) string {
		r.ID = "retry"
		resp := c.withSavePermission(r, "denied", true, func(context.Context) coreprotocol.Response {
			t.Fatal("unauthorized write")
			return coreprotocol.Response{}
		})(t.Context())
		return resp.Error.Code
	}
	stale := r
	stale.Owner.Epoch++
	foreign := r
	foreign.WorkspaceID = "other"
	for _, got := range []string{retry(remote, r), retry(other, r), retry(local, stale), retry(local, foreign)} {
		if got != "permission_expired" {
			t.Fatal(got)
		}
	}
	// A malformed digest fails before any OS prompt. It still consumes the
	// refusal, so even this same local caller cannot use it twice.
	if retry(local, r) != "permission_refused" || retry(local, r) != "permission_expired" {
		t.Fatal("refusal was not single use")
	}
}
