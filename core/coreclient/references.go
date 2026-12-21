package coreclient

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"sync"
	"time"

	"crude/workspace/promptrefs"

	"crude/agent/prompthistory"
	"crude/agent/sessiondb"
	"crude/core/coreprotocol"
	"crude/types/attachment"
)

// referenceCallTimeout bounds one reference request; content transfers are
// chunked, so this covers the slowest acceptable 64 MiB exchange.
const referenceCallTimeout = 2 * time.Minute

// References is a session's reference replica. Reads are local; every write is
// a core request whose exact result is installed. AddExisting installs a remote
// result; it never writes an attachment, allocates a label, or persists.
type References struct {
	mu          sync.RWMutex
	refs        map[string]sessiondb.Reference
	revisions   map[string]string
	client      *Client
	workspaceID string
	sessionID   string
}

func NewReferences() *References {
	return &References{refs: make(map[string]sessiondb.Reference), revisions: make(map[string]string)}
}

func newSessionReferences(view *WorkspaceView, sessionID string) *References {
	r := NewReferences()
	r.client, r.workspaceID, r.sessionID = view.Client, view.ID, sessionID
	return r
}

var _ promptrefs.SessionStore = (*References)(nil)

var errReferencesDetached = errors.New("references are not attached to a core session")

func (r *References) call() (*WorkspaceView, string, error) {
	if r == nil {
		return nil, "", errReferencesDetached
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.client == nil || r.workspaceID == "" || r.sessionID == "" {
		return nil, "", errReferencesDetached
	}
	return &WorkspaceView{Client: r.client, ID: r.workspaceID}, r.sessionID, nil
}

func (r *References) bind(view *WorkspaceView) {
	r.mu.Lock()
	r.client, r.workspaceID = view.Client, view.ID
	r.mu.Unlock()
}

// adopt installs a core result together with the revision fencing later writes.
func (r *References) adopt(view coreprotocol.ReferenceView) sessiondb.Reference {
	r.mu.Lock()
	defer r.mu.Unlock()
	if view.Reference.ID != "" {
		r.refs[view.Reference.ID] = view.Reference
		r.revisions[view.Reference.ID] = view.Revision
	}
	return view.Reference
}

// current returns the exact revisioned view a mutation must name. An unknown
// revision is fetched from the core rather than guessed.
func (r *References) current(ctx context.Context, id string) (coreprotocol.ReferenceView, error) {
	r.mu.RLock()
	ref, ok := r.refs[id]
	revision := r.revisions[id]
	r.mu.RUnlock()
	if ok && revision != "" {
		return coreprotocol.ReferenceView{Reference: ref, Revision: revision}, nil
	}
	view, session, err := r.call()
	if err != nil {
		return coreprotocol.ReferenceView{}, err
	}
	list, err := view.ListReferences(ctx, session)
	if err != nil {
		return coreprotocol.ReferenceView{}, err
	}
	var found *coreprotocol.ReferenceView
	for i := range list.References {
		r.adopt(list.References[i])
		if list.References[i].Reference.ID == id {
			found = &list.References[i]
		}
	}
	if found == nil {
		return coreprotocol.ReferenceView{}, fmt.Errorf("reference %s not found", id)
	}
	return *found, nil
}

func (r *References) CreateReference(req sessiondb.CreateRequest) (sessiondb.Reference, error) {
	return r.CreateReferenceWithProgress(context.Background(), req, nil)
}

// CreateReferenceWithProgress reports bytes written to the bulk stream. The
// last byte is not success: only the verified commit publishes a reference.
func (r *References) CreateReferenceWithProgress(parent context.Context, req sessiondb.CreateRequest, progress func(int64, int64)) (sessiondb.Reference, error) {
	view, session, err := r.call()
	if err != nil {
		return sessiondb.Reference{}, err
	}
	ctx, cancel := context.WithTimeout(parent, referenceCallTimeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return sessiondb.Reference{}, err
	}
	create := coreprotocol.ReferenceCreateRequest{Kind: req.Kind, Label: req.Label, Title: req.Title, Mime: req.Mime, Inline: req.Inline}
	// A path names a file on this client's machine; its bytes travel in frames.
	data := []byte(req.Content)
	if req.Kind == sessiondb.KindPastedImage {
		if req.Content != "" {
			return sessiondb.Reference{}, errors.New("image creation requires binary Data, not text Content")
		}
		data = req.Data
	} else if req.Kind == sessiondb.KindSelectedFile && req.Data != nil {
		data = req.Data
	}
	if req.Kind == sessiondb.KindCodeSelection {
		// The path names the file on the core; the captured lines travel as text.
		create.ServerPath, create.SourceLine, create.SourceColumn = req.SourcePath, req.SourceLine, req.SourceColumn
	} else if req.FilePath != "" {
		create.ServerPath = req.SourcePath
		file, size, digest, err := openUploadSource(ctx, req.FilePath)
		if err != nil {
			return sessiondb.Reference{}, err
		}
		defer func() { _ = file.Close() }()
		if size > 0 {
			return r.upload(ctx, view, session, create, file, size, digest, progress)
		}
		data = nil
	}
	if len(data) > coreprotocol.ReferenceMaxBytes {
		return sessiondb.Reference{}, fmt.Errorf("reference exceeds %d bytes", coreprotocol.ReferenceMaxBytes)
	}
	if len(data) == 0 {
		create.Data = data
		result, err := view.CreateReference(ctx, session, create)
		if err != nil {
			return sessiondb.Reference{}, err
		}
		return r.adopt(result), nil
	}
	digest := sha256.Sum256(data)
	return r.upload(ctx, view, session, create, bytes.NewReader(data), int64(len(data)), hex.EncodeToString(digest[:]), progress)
}

func (r *References) upload(ctx context.Context, view *WorkspaceView, session string, create coreprotocol.ReferenceCreateRequest, source io.Reader, size int64, digest string, progress func(int64, int64)) (sessiondb.Reference, error) {
	if progress != nil {
		progress(0, size)
	}
	result, err := view.Client.uploadReference(ctx, view.ID, coreprotocol.ReferenceUploadCommand{
		SessionID: session, Purpose: coreprotocol.ReferenceUploadCreate, Create: &create,
		Size: size, Digest: digest,
	}, source, progress)
	if err != nil {
		return sessiondb.Reference{}, err
	}
	return r.adopt(result), nil
}

// Keep one handle between hashing and sending. The bulk writer checks the
// length and digest again before the final frame, even if the source changes.
func openUploadSource(ctx context.Context, path string) (*os.File, int64, string, error) {
	before, err := os.Lstat(path)
	if err != nil {
		return nil, 0, "", err
	}
	if !before.Mode().IsRegular() || before.Size() > coreprotocol.ReferenceMaxBytes {
		return nil, 0, "", errors.New("choose a regular file of at most 64 MiB")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, 0, "", err
	}
	fail := func(err error) (*os.File, int64, string, error) {
		_ = f.Close()
		return nil, 0, "", err
	}
	info, err := f.Stat()
	if err != nil || !os.SameFile(info, before) || info.Size() != before.Size() {
		return fail(errors.New("the file changed before it opened"))
	}
	h := sha256.New()
	buf := make([]byte, min(info.Size(), coreprotocol.BulkChunkBytes))
	for left := info.Size(); left > 0; {
		if err := ctx.Err(); err != nil {
			return fail(err)
		}
		n, err := io.ReadFull(f, buf[:min(left, int64(len(buf)))])
		if err != nil {
			return fail(err)
		}
		_, _ = h.Write(buf[:n])
		left -= int64(n)
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return fail(err)
	}
	return f, info.Size(), hex.EncodeToString(h.Sum(nil)), nil
}

// PreparePastedTextFile materializes inline text on its owning core, never in a shell cache.
func (r *References) PreparePastedTextFile(ctx context.Context, expected sessiondb.Reference) (sessiondb.Reference, error) {
	v, session, err := r.call()
	if err != nil {
		return sessiondb.Reference{}, err
	}
	current, err := r.current(ctx, expected.ID)
	if err != nil {
		return sessiondb.Reference{}, err
	}
	if current.Reference != expected || expected.SessionID != session {
		return sessiondb.Reference{}, errors.New("attachment changed; open it again")
	}
	var out coreprotocol.ReferenceView
	err = v.Client.Call(ctx, v.ID, coreprotocol.ReferencePrepareTextFile, &coreprotocol.ReferenceCommand{SessionID: session, ID: expected.ID, Revision: current.Revision}, &out)
	if err != nil {
		return sessiondb.Reference{}, err
	}
	return r.adopt(out), nil
}

func (r *References) ReadReferenceContent(id string) (string, bool, error) {
	view, session, err := r.call()
	if err != nil {
		return "", false, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), referenceCallTimeout)
	defer cancel()
	current, err := r.current(ctx, id)
	if err != nil {
		return "", false, err
	}
	result, err := view.ReadReferenceContent(ctx, session, id)
	if err != nil {
		return "", false, err
	}
	if err := validateReferenceRead(current, result.View); err != nil {
		return "", false, err
	}
	return string(result.Data), result.ReadOnly, nil
}

// Bulk metadata deliberately omits Content: those bytes travel once in the
// verified body. It is not a complete entity and must never replace the replica
// reference. The opaque revision still fences the entire canonical entity.
func validateReferenceRead(expected, metadata coreprotocol.ReferenceView) error {
	projection := expected.Reference
	projection.Content = ""
	if expected.Revision == "" || metadata.Revision != expected.Revision || metadata.Reference != projection {
		return errors.New("attachment changed while reading; open its current reference again")
	}
	return nil
}

// ReadReferenceMedia downloads original bytes through the exact session owner;
// remote FilePath metadata is never read as a client-local file.
func (r *References) ReadReferenceMedia(ctx context.Context, expected sessiondb.Reference) ([]byte, error) {
	view, session, err := r.call()
	if err != nil {
		return nil, err
	}
	current, err := r.current(ctx, expected.ID)
	if err != nil {
		return nil, err
	}
	if current.Reference != expected || expected.SessionID != session {
		return nil, errors.New("attachment changed or belongs to another session")
	}
	result, err := view.DownloadReferenceMedia(ctx, session, expected.ID)
	if err != nil {
		return nil, err
	}
	if err := validateReferenceRead(current, result.View); err != nil {
		return nil, err
	}
	return result.Data, nil
}

func (r *References) SaveReferenceContent(expected sessiondb.Reference, original, content string) error {
	view, session, err := r.call()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), referenceCallTimeout)
	defer cancel()
	current, err := r.current(ctx, expected.ID)
	if err != nil {
		return err
	}
	if current.Reference != expected {
		return errors.New("reference changed since it was opened")
	}
	result, err := view.SaveReferenceContent(ctx, session, current, original, content)
	if err != nil {
		return err
	}
	r.adopt(result)
	return nil
}

func (r *References) ImportReference(old sessiondb.Reference) (sessiondb.Reference, error) {
	view, session, err := r.call()
	if err != nil {
		return sessiondb.Reference{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), referenceCallTimeout)
	defer cancel()
	current, err := r.current(ctx, old.ID)
	if err != nil {
		return sessiondb.Reference{}, err
	}
	result, err := view.ImportReference(ctx, session, current)
	if err != nil {
		return sessiondb.Reference{}, err
	}
	return r.adopt(result), nil
}

// ImportReferenceFrom copies an attachment of another session of this
// workspace into this session, for a prompt copied in one session and pasted
// in another. The same session reuses ImportReference.
func (r *References) ImportReferenceFrom(source promptrefs.SessionStore, old sessiondb.Reference) (sessiondb.Reference, error) {
	src, ok := source.(*References)
	if !ok || src == r {
		return r.ImportReference(old)
	}
	view, session, err := r.call()
	if err != nil {
		return sessiondb.Reference{}, err
	}
	src.mu.RLock()
	sameWorkspace := src.client == r.client && src.workspaceID == view.ID
	src.mu.RUnlock()
	if !sameWorkspace {
		return sessiondb.Reference{}, errors.New("the attachment belongs to another workspace")
	}
	ctx, cancel := context.WithTimeout(context.Background(), referenceCallTimeout)
	defer cancel()
	current, err := src.current(ctx, old.ID)
	if err != nil {
		return sessiondb.Reference{}, err
	}
	_, sourceSession, err := src.call()
	if err != nil {
		return sessiondb.Reference{}, err
	}
	result, err := view.ImportReferenceFrom(ctx, session, sourceSession, current)
	if err != nil {
		return sessiondb.Reference{}, err
	}
	return r.adopt(result), nil
}

// RestorePrompt imports a prompt-history entry's attachments into this session.
// The core owns prompt history, so the entry is named by its exact identity.
func (r *References) RestorePrompt(entry prompthistory.Entry) (string, []attachment.Target, error) {
	view, session, err := r.call()
	if err != nil {
		return "", nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), referenceCallTimeout)
	defer cancel()
	result, err := view.RestorePromptHistory(ctx, session, entry.ID)
	if err != nil {
		return "", nil, err
	}
	for _, ref := range result.References {
		r.adopt(ref)
	}
	return result.Text, result.Attachments, nil
}

func (r *References) DeleteReference(id string) error {
	view, session, err := r.call()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), referenceCallTimeout)
	defer cancel()
	current, err := r.current(ctx, id)
	if err != nil {
		return err
	}
	if err := view.DeleteReference(ctx, session, current); err != nil {
		return err
	}
	r.mu.Lock()
	delete(r.refs, id)
	delete(r.revisions, id)
	r.mu.Unlock()
	return nil
}

func (r *References) RenameReference(id, label string) (string, bool) {
	view, session, err := r.call()
	if err != nil {
		return "", false
	}
	ctx, cancel := context.WithTimeout(context.Background(), referenceCallTimeout)
	defer cancel()
	current, err := r.current(ctx, id)
	if err != nil {
		return "", false
	}
	result, err := view.RenameReference(ctx, session, current, label)
	if err != nil {
		return "", false
	}
	return r.adopt(result).DisplayName(), true
}

// Reference returns the reference with the given id.
func (r *References) Reference(id string) (sessiondb.Reference, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	ref, ok := r.refs[id]
	return ref, ok
}

func (r *References) ListReferences() []sessiondb.Reference {
	r.mu.RLock()
	defer r.mu.RUnlock()
	refs := make([]sessiondb.Reference, 0, len(r.refs))
	for _, ref := range r.refs {
		if ref.Active() {
			refs = append(refs, ref)
		}
	}
	sort.Slice(refs, func(i, j int) bool {
		if refs[i].CreatedAt != refs[j].CreatedAt {
			return refs[i].CreatedAt < refs[j].CreatedAt
		}
		return refs[i].ID < refs[j].ID
	})
	return refs
}

func (r *References) AddExisting(ref sessiondb.Reference) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.refs == nil {
		r.refs = make(map[string]sessiondb.Reference)
	}
	if ref.ID != "" {
		r.refs[ref.ID] = ref
	}
}

func (r *References) install(refs []sessiondb.Reference) {
	r.mu.Lock()
	defer r.mu.Unlock()
	previousRefs, previousRevisions := r.refs, r.revisions
	r.refs = make(map[string]sessiondb.Reference, len(refs))
	r.revisions = make(map[string]string, len(refs))
	for _, ref := range refs {
		if ref.ID != "" {
			r.refs[ref.ID] = ref
			// A snapshot carries no revision; keep one only for an unchanged entity.
			if old, ok := previousRefs[ref.ID]; ok && old == ref {
				r.revisions[ref.ID] = previousRevisions[ref.ID]
			}
		}
	}
}
