package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"sort"
	"strings"
	"sync"
	"unicode/utf8"

	"crude/workspace/promptrefs"

	"crude/agent/prompthistory"
	"crude/agent/provider"
	"crude/agent/sessiondb"
	"crude/core/coreprotocol"
	"crude/core/internal/rpccall"
	"crude/workspace"
)

// Bridge mutations serialize against other bridge operations for this store.
// The actor must keep the captured session alive until its worker is joined.
var referenceCommandMu sync.Mutex

func referenceMutation(method string) bool {
	switch method {
	case coreprotocol.ReferenceCreate, coreprotocol.ReferencePrepareTextFile, coreprotocol.ReferenceImport, coreprotocol.ReferenceSaveContent, coreprotocol.ReferenceRename, coreprotocol.ReferenceDelete, coreprotocol.HistoryRecord, coreprotocol.HistoryRestore, coreprotocol.HistoryImportAttachment:
		return true
	}
	return false
}

func referenceView(ref sessiondb.Reference) coreprotocol.ReferenceView {
	return coreprotocol.ReferenceView{Reference: ref, Revision: entityRevision(ref)}
}

func referenceCanNameSource(kind sessiondb.Kind) bool {
	return kind == sessiondb.KindCodeSelection || kind == sessiondb.KindSelectedFile || kind == sessiondb.KindPastedImage
}

// prepareReferences resolves the exact session on the actor, never on a worker.
// Application history needs one injected global owner plus its persistence path;
// a client-local or workspace-local history writer is deliberately not invented.
func (a *actor) prepareReferences(request coreprotocol.Request) (func(context.Context) coreprotocol.Response, bool) {
	switch request.Method {
	case coreprotocol.HistoryRecord, coreprotocol.HistoryRestore, coreprotocol.HistoryReadMedia, coreprotocol.HistoryImportAttachment:
		return a.prepareHistory(request), true
	case coreprotocol.ReferenceCreate, coreprotocol.ReferencePrepareTextFile, coreprotocol.ReferenceImport, coreprotocol.ReferenceReadContent, coreprotocol.ReferenceReadMedia, coreprotocol.ReferenceSaveContent, coreprotocol.ReferenceRename, coreprotocol.ReferenceDelete, coreprotocol.ReferenceList:
	default:
		return nil, false
	}
	var input coreprotocol.ReferenceCommand
	if err := rpccall.DecodeRequest(request, &input); err != nil {
		return func(context.Context) coreprotocol.Response {
			return rpccall.Fault(request, "invalid_request", err.Error())
		}, true
	}
	var owner *workspace.Session
	for _, candidate := range a.ws.Sessions {
		if candidate.SessionID == input.SessionID {
			owner = candidate
			break
		}
	}
	if input.SessionID == "" || owner == nil || owner.RefStore == nil {
		return func(context.Context) coreprotocol.Response {
			return rpccall.Fault(request, "session_missing", "exact reference session is not open")
		}, true
	}
	store := owner.RefStore
	if request.Method == coreprotocol.ReferenceImport && input.SourceSessionID != "" && input.SourceSessionID != input.SessionID {
		return a.prepareCrossSessionImport(request, input, store), true
	}
	return func(ctx context.Context) coreprotocol.Response {
		if err := ctx.Err(); err != nil {
			return rpccall.Fault(request, "cancelled", err.Error())
		}
		value, err := runReferenceCommand(ctx, store, request.Method, input)
		if err != nil {
			return rpccall.Fault(request, "reference_failed", err.Error())
		}
		return rpccall.RespondValue(request, value)
	}, true
}

// prepareCrossSessionImport copies one exact attachment revision from another
// open session of this workspace into the destination session's own storage.
func (a *actor) prepareCrossSessionImport(request coreprotocol.Request, input coreprotocol.ReferenceCommand, store promptrefs.SessionStore) func(context.Context) coreprotocol.Response {
	var source promptrefs.SessionStore
	for _, candidate := range a.ws.Sessions {
		if candidate.SessionID == input.SourceSessionID && candidate.RefStore != nil {
			source = candidate.RefStore
			break
		}
	}
	return func(ctx context.Context) coreprotocol.Response {
		if err := ctx.Err(); err != nil {
			return rpccall.Fault(request, "cancelled", err.Error())
		}
		if source == nil {
			return rpccall.Fault(request, "session_missing", "the session the attachment came from is not open")
		}
		referenceCommandMu.Lock()
		defer referenceCommandMu.Unlock()
		ref, ok := source.Reference(input.ID)
		if !ok || !ref.Active() || ref.SessionID != input.SourceSessionID {
			return rpccall.Fault(request, "reference_failed", "reference is missing, inactive, or belongs to another session")
		}
		if input.Revision == "" || input.Revision != entityRevision(ref) {
			return rpccall.Fault(request, "reference_failed", "reference changed since it was copied")
		}
		created, err := store.ImportReference(ref)
		if err != nil {
			return rpccall.Fault(request, "reference_failed", err.Error())
		}
		return rpccall.RespondValue(request, wire(referenceView(created)))
	}
}

func runReferenceCommand(ctx context.Context, store promptrefs.SessionStore, method string, in coreprotocol.ReferenceCommand) (coreprotocol.Value, error) {
	referenceCommandMu.Lock()
	defer referenceCommandMu.Unlock()
	if method == coreprotocol.ReferenceList {
		out := coreprotocol.ReferenceListResult{References: []coreprotocol.ReferenceView{}}
		for _, ref := range store.ListReferences() {
			out.References = append(out.References, referenceView(ref))
		}
		sort.Slice(out.References, func(i, j int) bool {
			return out.References[i].Reference.CreatedAt < out.References[j].Reference.CreatedAt
		})
		return wire(out), nil
	}
	if method == coreprotocol.ReferenceCreate {
		if in.Create == nil {
			return nil, errors.New("reference creation data is required")
		}
		req := *in.Create
		if len(req.Data) > coreprotocol.ReferenceMaxBytes {
			return nil, errors.New("upload exceeds 64 MiB bound")
		}
		if len(req.Data) > coreprotocol.ReferenceUploadMaxBytes && (req.Kind == "" || req.Kind == sessiondb.KindPastedText || req.Inline) {
			return nil, errors.New("large text must use a file-backed reference")
		}
		if req.Label != "" && (!strings.HasPrefix(req.Label, "[") || !strings.HasSuffix(req.Label, "]") || strings.ContainsAny(req.Label, `/\\`)) {
			return nil, errors.New("invalid reference label")
		}
		if req.ServerPath != "" && !referenceCanNameSource(req.Kind) {
			return nil, errors.New("server path requires a file reference")
		}
		var content string
		filePath, sourcePath := req.ServerPath, ""
		if req.Kind != sessiondb.KindCodeSelection && (req.SourceLine != 0 || req.SourceColumn != 0) {
			return nil, errors.New("source coordinates require a code selection")
		}
		var fileData []byte
		switch req.Kind {
		case sessiondb.KindSkillMention, sessiondb.KindMCPServerMention:
			content = string(req.Data)
			if _, err := (sessiondb.Reference{Kind: req.Kind, Content: content}).CapabilityMention(); err != nil {
				return nil, err
			}
		case "", sessiondb.KindPastedText, sessiondb.KindPastedTextFile:
			if !utf8.Valid(req.Data) {
				return nil, errors.New("text must be valid UTF-8")
			}
			content = string(req.Data)
		case sessiondb.KindPastedImage:
			if len(req.Data) == 0 || !strings.HasPrefix(req.Mime, "image/") {
				return nil, errors.New("image requires explicit bytes and image MIME type")
			}
			if err := provider.ValidateImageBytes(req.Mime, req.Data); err != nil {
				return nil, err
			}
			content, fileData = "", req.Data
			filePath, sourcePath = "", req.ServerPath
		case sessiondb.KindSelectedFile:
			// A shell names a file on the core's host or uploads the bytes of
			// a file on its own machine; the session keeps its own copy.
			if req.ServerPath == "" && len(req.Data) == 0 {
				return nil, errors.New("selected file requires a server path or its bytes")
			}
			content, fileData = "", req.Data
			sourcePath = req.ServerPath
			if len(fileData) > 0 {
				filePath = "" // Store the uploaded snapshot separately from its source.
			}
		case sessiondb.KindCodeSelection:
			content = string(req.Data)
			// Data is the captured text of the lines; ServerPath names the file.
			start, end, ok := sessiondb.Reference{Kind: req.Kind, Title: req.Title}.CodeLines()
			if req.ServerPath == "" || !ok || req.SourceLine < start || req.SourceLine > end || req.SourceColumn < 1 ||
				!utf8.Valid(req.Data) || len(req.Data) > sessiondb.CodeSelectionMaxBytes {
				return nil, errors.New("code selection requires a file, a position inside its line range and at most 64 KiB of UTF-8 text")
			}
			filePath, sourcePath = "", req.ServerPath
		default:
			return nil, errors.New("reference kind is not supported for creation")
		}
		ref, err := store.CreateReference(sessiondb.CreateRequest{Kind: req.Kind, Label: req.Label, Title: req.Title, Mime: req.Mime,
			Content: content, Data: fileData, FilePath: filePath, SourcePath: sourcePath, SourceLine: req.SourceLine, SourceColumn: req.SourceColumn, Inline: req.Inline})
		return wire(referenceView(ref)), err
	}
	ref, ok := store.Reference(in.ID)
	if !ok || !ref.Active() || ref.SessionID != in.SessionID {
		return nil, errors.New("reference is missing, inactive, or belongs to another session")
	}
	if in.Revision != "" && in.Revision != entityRevision(ref) {
		return nil, errors.New("reference changed since it was opened")
	}
	if referenceMutation(method) && in.Revision == "" {
		return nil, errors.New("exact reference revision is required")
	}
	switch method {
	case coreprotocol.ReferencePrepareTextFile:
		updated, err := store.PreparePastedTextFile(ctx, ref)
		return wire(referenceView(updated)), err
	case coreprotocol.ReferenceImport:
		created, err := store.ImportReference(ref)
		return wire(referenceView(created)), err
	case coreprotocol.ReferenceReadContent, coreprotocol.ReferenceReadMedia:
		var data []byte
		var readOnly bool
		var err error
		if method == coreprotocol.ReferenceReadMedia {
			readOnly = true
			if ref.FilePath == "" {
				return nil, errors.New("reference has no media file")
			}
			data, err = prompthistory.ReadAttachment(ref.FilePath)
		} else {
			var text string
			text, readOnly, err = store.ReadReferenceContent(ref.ID)
			data = []byte(text)
		}
		if err != nil {
			return nil, err
		}
		if len(data) > coreprotocol.ReferenceMaxBytes {
			return nil, errors.New("content exceeds 64 MiB read bound")
		}
		return wired(referenceChunk(referenceView(ref), data, readOnly, in.Offset, in.Digest))
	case coreprotocol.ReferenceSaveContent:
		if len(in.Content) > coreprotocol.ReferenceUploadMaxBytes || len(in.Original) > coreprotocol.ReferenceUploadMaxBytes {
			return nil, errors.New("editable text exceeds 16 MiB")
		}
		if err := store.SaveReferenceContent(ref, in.Original, in.Content); err != nil {
			return nil, err
		}
		updated, _ := store.Reference(ref.ID)
		return wire(referenceView(updated)), nil
	case coreprotocol.ReferenceRename:
		label, ok := store.RenameReference(ref.ID, in.Label)
		if !ok {
			return nil, errors.New("reference rename failed")
		}
		ref.Label = label
		return wire(referenceView(ref)), nil
	case coreprotocol.ReferenceDelete:
		return wire(coreprotocol.Empty{}), store.DeleteReference(ref.ID)
	}
	return nil, errors.New("unknown reference operation")
}

func referenceChunk(view coreprotocol.ReferenceView, data []byte, readOnly bool, offset int64, expected string) (coreprotocol.ReferenceContentResult, error) {
	hash := sha256.Sum256(data)
	digest := hex.EncodeToString(hash[:])
	if len(data) > coreprotocol.ReferenceMaxBytes || offset != 0 || expected != "" {
		return coreprotocol.ReferenceContentResult{}, errors.New("invalid offset or content changed during download")
	}
	return coreprotocol.ReferenceContentResult{View: view, Data: data, ReadOnly: readOnly, Total: int64(len(data)), Next: int64(len(data)), Digest: digest}, nil
}
