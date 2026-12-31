package workspace

import (
	"context"
	"errors"
	"path/filepath"

	"crude/agent/session"
	"crude/agent/sessionimport"
	"crude/types/usertext"
)

// HistoryPreview is a session of another agent as Crude would save it: the
// whole source record, the digest that an import must match, and the Crude
// session that already holds it, if any.
type HistoryPreview struct {
	Record *sessionimport.Session `json:"record"`
	Digest string                 `json:"digest"`
	// Imported is the saved Crude session that holds this source session.
	Imported string `json:"imported,omitempty"`
	// Changed reports that the source changed after that import.
	Changed bool `json:"changed,omitempty"`
}

// HistoryImportRequest names a previewed session to save as a new Crude
// session.
type HistoryImportRequest struct {
	Entry  sessionimport.Entry `json:"entry"`
	Digest string              `json:"digest"`
	// Again keeps an earlier import of the same source session and adds a
	// new one.
	Again bool `json:"again,omitempty"`
	// ContinueAccount names an agent program account. The saved session
	// then goes on in that agent: its next turn resumes the source session
	// in the agent program, which can change the agent's own files. Empty
	// keeps the import read-only.
	ContinueAccount string `json:"continue_account,omitempty"`
}

// HistoryPage lists the sessions that other agents keep on this computer.
// It reads the agents' files and starts no agent.
func (w *Workspace) HistoryPage(ctx context.Context, q sessionimport.Query) (sessionimport.Page, error) {
	return w.HistoryDiscovery().Page(ctx, q)
}

// HistoryRead reads one listed session whole, for its preview.
func (w *Workspace) HistoryRead(ctx context.Context, entry sessionimport.Entry) (HistoryPreview, error) {
	return w.HistoryDiscovery().Read(ctx, entry)
}

// Page runs the full-record catalog listing with the same privacy policy.
func (h HistoryDiscovery) Page(ctx context.Context, q sessionimport.Query) (sessionimport.Page, error) {
	return h.catalog(false).Page(ctx, q)
}

// Read validates the locator against the current allowed roots.
func (h HistoryDiscovery) Read(ctx context.Context, entry sessionimport.Entry) (HistoryPreview, error) {
	record, err := h.catalog(false).Read(ctx, entry)
	if err != nil {
		return HistoryPreview{}, err
	}
	preview := HistoryPreview{Record: record, Digest: session.HistoryDigest(record)}
	if id, digest, ok := session.FindImportedHistory(h.dir, record.Source, record.ID); ok {
		preview.Imported, preview.Changed = id, digest != preview.Digest
	}
	return preview, nil
}

// PrepareHistoryImport saves a previewed session of another agent as a new
// Crude session of this workspace and opens it. The session reads the source
// again and saves it only when it is the session that the person previewed.
// It uses the workspace's own agent settings: continuing it in the agent
// that wrote it is a separate step.
func (w *Workspace) PrepareHistoryImport(request HistoryImportRequest) (*InvocationLifecycleOperation, error) {
	if request.Digest == "" || request.Entry.Source == "" || request.Entry.Locator == "" {
		return nil, errors.New("an import names one previewed session")
	}
	if w.sender == nil {
		return nil, errors.New("session event transport is unavailable")
	}
	op, err := w.prepareSessionLifecycle("", w.sessionCfg, w.homeDir, true)
	if err != nil {
		return nil, err
	}
	discovery := w.HistoryDiscovery()
	op.fork = func(ctx context.Context) error {
		record, err := discovery.catalog(false).Read(ctx, request.Entry)
		if err != nil {
			return err
		}
		if request.ContinueAccount != "" && !sameFolder(record.Workspace, op.root) {
			return usertext.InputError("This session belongs to another folder. Open that folder in Crude to continue the session in its agent.")
		}
		dir := filepath.Join(op.directory, "sessions")
		// Continuing always makes a new session, which the agent binds to.
		again := request.Again || request.ContinueAccount != ""
		id, err := session.ImportHistory(ctx, op.cfg, op.home, dir, op.root, record, request.Digest, again)
		if held, ok := errors.AsType[*session.HistoryImported](err); ok && !held.Changed && request.ContinueAccount == "" {
			// Another import of the same session finished first.
			id, err = held.Session, nil
		}
		if err != nil {
			return err
		}
		if request.ContinueAccount != "" {
			if err := session.ContinueInAgent(ctx, op.cfg, op.home, dir, id, request.ContinueAccount, session.AgentDefaultModel, record.ID, op.root); err != nil {
				return err
			}
		}
		op.sessionID = id
		return nil
	}
	return &InvocationLifecycleOperation{op: op}, nil
}

// ImportHistory saves and opens a previewed session of another agent, like
// OpenAgentSession.
func (w *Workspace) ImportHistory(request HistoryImportRequest) *NewSessionResult {
	op, err := w.PrepareHistoryImport(request)
	if err != nil {
		return &NewSessionResult{Error: err.Error(), Reason: usertext.Reason(err)}
	}
	return w.ApplyAgentSession(op.Run(context.Background()))
}

// sameFolder reports whether a source session's folder is the workspace
// root. A session that recorded no folder can continue in any folder.
func sameFolder(folder, root string) bool {
	return folder == "" || filepath.Clean(folder) == filepath.Clean(root)
}
