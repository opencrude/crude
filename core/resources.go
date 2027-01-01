package core

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"crude/workspace/docsave"
	"crude/workspace/livedoc"

	"crude/workspace/terminalruntime"

	"crude/core/coreprotocol"
	"crude/core/corewire"
	"crude/core/internal/rpccall"
	"crude/core/projectpath"
	"crude/internal/terminalvt"
	"crude/types/usertext"
	"crude/workspace/document"
)

// An uncertain outcome or conflict must keep its recovery path even when a
// wrapped cause also names a disk error.
func resourceFaultCode(err error) string {
	switch {
	case errors.Is(err, docsave.ErrUncertain):
		return "outcome_uncertain"
	case errors.Is(err, terminalruntime.ErrControl):
		return coreprotocol.FaultTerminalControl
	case errors.Is(err, docsave.ErrConflict):
		return coreprotocol.FaultDocumentConflict
	case usertext.IsDiskFull(err):
		return coreprotocol.FaultDiskFull
	default:
		return "resource_failed"
	}
}

// prepareResource captures exact workspace-owned service lifetimes. A client
// never supplies an in-process owner, callback, service handle or database.
func (a *actor) prepareResource(request coreprotocol.Request) (func(context.Context) coreprotocol.Response, bool) {
	return a.prepareClientResource(request, nil)
}

func (a *actor) prepareClientResource(request coreprotocol.Request, client *Connection) (func(context.Context) coreprotocol.Response, bool) {
	owner := document.Owner{ClientID: request.Owner.ClientID, Epoch: request.Owner.Epoch}
	controller := terminalruntime.Controller{ClientID: owner.ClientID, Epoch: owner.Epoch}
	docs, terminals, manager := a.ws.LiveDocuments, a.ws.Terminals, a.ws.TermMgr
	bad := func(err error) (func(context.Context) coreprotocol.Response, bool) {
		return func(context.Context) coreprotocol.Response {
			return rpccall.FaultOf(request, "invalid_request", err)
		}, true
	}
	ok := func(value coreprotocol.Value, err error) coreprotocol.Response {
		if err != nil {
			return rpccall.FaultOf(request, resourceFaultCode(err), err)
		}
		return rpccall.RespondValue(request, value)
	}
	switch request.Method {
	case coreprotocol.DocumentCompareUntitled:
		var input coreprotocol.ReviewedEditRequest
		if err := rpccall.DecodeRequest(request, &input); err != nil {
			return bad(err)
		}
		return func(ctx context.Context) coreprotocol.Response {
			value, err := docs.ReadUntitledOverwrite(ctx, owner, input.ID, input.Digest)
			return ok(&coreprotocol.UntitledComparisonReply{Comparison: value}, err)
		}, true
	case coreprotocol.DocumentCreateUntitled:
		var input coreprotocol.DocumentCreateUntitledRequest
		if err := rpccall.DecodeRequest(request, &input); err != nil {
			return bad(err)
		}
		encoding := a.ws.EffectiveAppSettings().Editor.NewFileEncoding
		return func(context.Context) coreprotocol.Response {
			value, err := docs.CreateUntitled(owner, encoding, input.Name, input.Text)
			if errors.Is(err, document.ErrLimit) && usertext.Reason(err) != "" {
				return rpccall.FaultOf(request, coreprotocol.FaultOpenFile, usertext.InputError(usertext.Reason(err)))
			}
			return ok(wire(value), err)
		}, true
	case coreprotocol.DocumentOpenUntitled:
		var input coreprotocol.DocumentReadRequest
		if err := rpccall.DecodeRequest(request, &input); err != nil {
			return bad(err)
		}
		return func(context.Context) coreprotocol.Response {
			value, err := docs.OpenUntitled(owner, input.ID)
			return ok(wire(value), err)
		}, true
	case coreprotocol.DocumentSaveUntitled, coreprotocol.DocumentReviewUntitled:
		var input coreprotocol.DocumentSaveUntitledRequest
		if err := rpccall.DecodeRequest(request, &input); err != nil {
			return bad(err)
		}
		if input.Permission != "" && (request.Method != coreprotocol.DocumentSaveUntitled || client == nil || request.JSON) {
			return bad(errors.New("only the user can request access for a save"))
		}
		if err := projectpath.ValidateFileName(input.Name); err != nil {
			return bad(err)
		}
		if !filepath.IsAbs(input.Directory) || !filepath.IsLocal(input.Name) {
			return bad(fmt.Errorf("choose an absolute folder and a valid file name"))
		}
		if request.Method == coreprotocol.DocumentReviewUntitled {
			if a.ws.LocalHistory == nil || a.ws.FileOps == nil {
				return bad(errors.New("safe file replacement is unavailable"))
			}
			return func(ctx context.Context) coreprotocol.Response {
				value, err := docs.PrepareUntitledOverwrite(ctx, owner, input.ID, input.Revision, filepath.Join(input.Directory, input.Name), input.Encoding)
				if err != nil {
					return rpccall.FaultOf(request, "review_failed", err)
				}
				return rpccall.Respond(request, coreprotocol.ReviewedEditReply{Preview: value})
			}, true
		}
		root, path := a.ws.RootPath, filepath.Join(input.Directory, input.Name)
		manual := request.Method == coreprotocol.DocumentSaveUntitled
		return client.withSavePermission(request, input.Permission, manual, func(ctx context.Context) coreprotocol.Response {
			notice := a.firstSaves.Track(input.ID, root, path, input.Encoding)
			value, err := docs.SaveUntitled(ctx, owner, input.ID, input.Revision, path, input.Encoding)
			if err != nil {
				a.firstSaves.Discard(input.ID, notice)
			}
			if errors.Is(err, livedoc.ErrDocumentSaveUncertain) {
				return rpccall.FaultOf(request, "outcome_uncertain", err)
			}
			if errors.Is(err, docsave.ErrConflict) {
				return rpccall.FaultOf(request, "destination_exists", usertext.InputError("A file or open document uses this name."))
			}
			return client.saveResponse(request, input.Permission, err, ok(wire(value), err))
		}), true
	case coreprotocol.DocumentOpen, coreprotocol.DocumentOpenUnsaved:
		var input coreprotocol.DocumentOpenRequest
		var unsaved coreprotocol.DocumentReadRequest
		if request.Method == coreprotocol.DocumentOpenUnsaved {
			if err := rpccall.DecodeRequest(request, &unsaved); err != nil || unsaved.ID == "" {
				return bad(document.ErrRequest)
			}
			input.WithEditorConfig = true
		} else if err := rpccall.DecodeRequest(request, &input); err != nil {
			return bad(err)
		}
		return func(ctx context.Context) coreprotocol.Response {
			var value document.Snapshot
			var err error
			if unsaved.ID != "" {
				value, err = docs.OpenUnsaved(owner, unsaved.ID)
				if errors.Is(err, os.ErrNotExist) {
					return rpccall.FaultOf(request, coreprotocol.FaultOpenFile, usertext.InputError("This document no longer has unsaved changes. Refresh the list."))
				}
			} else {
				value, err = docs.OpenPath(owner, input.Path, input.ExistingOnly)
			}
			switch {
			case errors.Is(err, livedoc.ErrFileTooLarge):
				return rpccall.FaultOf(request, coreprotocol.FaultFileTooLarge, usertext.InputError(usertext.Reason(err)))
			case errors.Is(err, livedoc.ErrNotText):
				return rpccall.FaultOf(request, coreprotocol.FaultFileNotEditable, usertext.InputError(usertext.Reason(err)))
			case errors.Is(err, document.ErrLimit):
				return rpccall.FaultOf(request, coreprotocol.FaultOpenFile, usertext.InputError(usertext.ReasonOr(err, "The workspace has reached its document storage limit.")))
			case errors.Is(err, os.ErrPermission):
				return rpccall.FaultOf(request, coreprotocol.FaultOpenFile, usertext.InputError("The host account cannot read this file. Check its permissions."))
			}
			if input.ExistingOnly && errors.Is(err, os.ErrNotExist) {
				return rpccall.FaultOf(request, coreprotocol.FaultFileNotFound, usertext.InputError("The file no longer exists."))
			}
			if err == nil && input.WithEditorConfig && value.Path != "" {
				path, choices, readErr := docs.EditorConfig(ctx, owner, value.ID)
				config := &document.OpenConfiguration{Path: path, Choices: choices}
				if readErr != nil {
					config.Error = readErr.Error()
				}
				value.OpenConfig = config
			}
			return ok(wire(value), err)
		}, true
	case coreprotocol.DocumentEditorConfig:
		var input coreprotocol.DocumentReadRequest
		if err := rpccall.DecodeRequest(request, &input); err != nil {
			return bad(err)
		}
		return func(ctx context.Context) coreprotocol.Response {
			path, choices, err := docs.EditorConfig(ctx, owner, input.ID)
			return ok(wire(coreprotocol.EditorConfigReply{Path: path, Choices: choices}), err)
		}, true
	case coreprotocol.DocumentRead:
		var input coreprotocol.DocumentReadRequest
		if err := rpccall.DecodeRequest(request, &input); err != nil {
			return bad(err)
		}
		return func(context.Context) coreprotocol.Response {
			value, err := docs.Snapshot(input.ID)
			return ok(wire(value), err)
		}, true
	case coreprotocol.DocumentSync:
		var input coreprotocol.DocumentSyncRequest
		if err := rpccall.DecodeRequest(request, &input); err != nil {
			return bad(err)
		}
		return func(context.Context) coreprotocol.Response {
			value, err := docs.Sync(owner, input.ID, input.After)
			if err == nil && value.Msgsize() > corewire.MaxMessage/2 {
				value.Changes = nil
				value.Reset = true
			}
			return ok(wire(value), err)
		}, true
	case coreprotocol.DocumentClose:
		var input coreprotocol.DocumentReadRequest
		if err := rpccall.DecodeRequest(request, &input); err != nil {
			return bad(err)
		}
		return func(context.Context) coreprotocol.Response {
			err := docs.CloseView(owner, input.ID)
			if err == nil && client != nil {
				// The resource lane still excludes a reopen by the same
				// owner. A carrier reset alone must retain both resume bases.
				client.topicMu.Lock()
				client.stopResourceTopic(request.WorkspaceID + "/document/" + input.ID)
				client.stopResourceTopic(request.WorkspaceID + "/insight/" + input.ID)
				delete(client.documentTopicViews, request.WorkspaceID+"/"+input.ID)
				client.topicMu.Unlock()
			}
			return ok(wire(coreprotocol.Empty{}), err)
		}, true
	case coreprotocol.DocumentEdit:
		var input coreprotocol.DocumentEditRequest
		if err := rpccall.DecodeRequest(request, &input); err != nil {
			return bad(err)
		}
		user, db := client != nil && !request.JSON, a.ws.WorkspaceDB
		return func(ctx context.Context) coreprotocol.Response {
			value, err := docs.Apply(document.Change{DocumentID: input.ID, RequestID: request.ID, Owner: owner, BaseRevision: input.Revision, GroupID: input.Group, Edits: input.Edits, Following: input.Following})
			result := rpccall.RespondValue(request, wire(value))
			if err != nil {
				result.Error = coreprotocol.NewFault("resource_failed", err)
			} else if user && !document.IsUntitledID(input.ID) {
				// The edit is saved either way. The next report of the window
				// also brings the file back.
				_ = db.UseOpenFile(ctx, input.ID)
			}
			return result
		}, true
	case coreprotocol.DocumentFormat, coreprotocol.DocumentUndo, coreprotocol.DocumentRedo, coreprotocol.DocumentSave, coreprotocol.DocumentReload:
		var input coreprotocol.DocumentRevisionRequest
		if err := rpccall.DecodeRequest(request, &input); err != nil {
			return bad(err)
		}
		if input.Encoding != nil && (request.Method != coreprotocol.DocumentSave || !input.Encoding.Valid()) {
			return bad(errors.New("encoding applies only to a save with a supported file encoding"))
		}
		if input.Resolve != nil && request.Method != coreprotocol.DocumentReload {
			return bad(errors.New("a resolution applies only to a reload"))
		}
		manual := request.Method == coreprotocol.DocumentSave && input.Reason.Explicit() && input.Encoding == nil
		if input.Permission != "" && (!manual || client == nil || request.JSON) {
			return bad(errors.New("only the user can request access for a manual save"))
		}
		store, files := a.ws.LocalHistory, a.ws.FileOps
		return client.withSavePermission(request, input.Permission, manual, func(ctx context.Context) coreprotocol.Response {
			if request.Method == coreprotocol.DocumentReload {
				value, err := docs.Reload(ctx, owner, input.ID, request.ID, input.Revision, input.Resolve)
				return ok(wire(value), err)
			}
			if request.Method == coreprotocol.DocumentFormat {
				value, err := docs.Format(ctx, owner, input.ID, request.ID, input.Revision)
				return ok(wire(value), err)
			}
			if request.Method == coreprotocol.DocumentSave {
				if input.Encoding != nil {
					if err := a.firstSaves.BeforeConversion(ctx, input.ID, *input.Encoding); err != nil {
						return ok(nil, err)
					}
					value, err := docs.SaveWithEncoding(ctx, owner, input.ID, input.Revision, *input.Encoding, store, files)
					if errors.Is(err, livedoc.ErrDocumentSaveUncertain) {
						return rpccall.FaultOf(request, "outcome_uncertain", err)
					}
					return ok(wire(value), err)
				}
				value, err := docs.Save(ctx, owner, input.ID, input.Revision, input.Reason)
				return client.saveResponse(request, input.Permission, err, ok(wire(value), err))
			}
			if request.Method == coreprotocol.DocumentUndo {
				value, err := docs.Undo(owner, input.ID, request.ID, input.Revision)
				return ok(wire(value), err)
			}
			value, err := docs.Redo(owner, input.ID, request.ID, input.Revision)
			return ok(wire(value), err)
		}), true
	case coreprotocol.ProjectFormat:
		var input coreprotocol.ProjectFormatRequest
		if err := rpccall.DecodeRequest(request, &input); err != nil {
			return bad(err)
		}
		return func(ctx context.Context) coreprotocol.Response {
			if input.Selected || len(input.Paths) != 0 {
				value, err := a.ws.FormatSelectedFiles(ctx, input.Paths)
				return ok(wire(value), err)
			}
			value, err := a.ws.FormatProject(ctx)
			return ok(wire(value), err)
		}, true
	case coreprotocol.TerminalList:
		return func(context.Context) coreprotocol.Response {
			return ok(wire(coreprotocol.TerminalInfos(manager.List())), nil)
		}, true
	case coreprotocol.TerminalCreate:
		var input terminalruntime.CreateOptions
		if err := rpccall.DecodeRequest(request, &input); err != nil {
			return bad(err)
		}
		return func(context.Context) coreprotocol.Response {
			value, err := terminals.Create(input)
			return ok(wire(value), err)
		}, true
	case coreprotocol.TerminalOutput:
		var input terminalruntime.OutputQuery
		if err := rpccall.DecodeRequest(request, &input); err != nil {
			return bad(err)
		}
		return func(context.Context) coreprotocol.Response {
			value, err := terminals.ReadOutput(controller, input)
			return ok(wire(value), err)
		}, true
	case coreprotocol.TerminalStatus:
		var input coreprotocol.TerminalIDRequest
		if err := rpccall.DecodeRequest(request, &input); err != nil {
			return bad(err)
		}
		return func(context.Context) coreprotocol.Response {
			value, err := terminals.ProcessStatus(input.ID, controller)
			return ok(wire(value), err)
		}, true
	case coreprotocol.TerminalProcess:
		var input coreprotocol.TerminalProcessRequest
		if err := rpccall.DecodeRequest(request, &input); err != nil {
			return bad(err)
		}
		if input.Lease.Owner != controller {
			return bad(terminalruntime.ErrControl)
		}
		return func(ctx context.Context) coreprotocol.Response {
			if err := ctx.Err(); err != nil {
				return ok(wire(coreprotocol.Empty{}), err)
			}
			return ok(wire(coreprotocol.Empty{}), terminals.ControlProcess(input.Lease, input.Action))
		}, true
	case coreprotocol.TerminalWait:
		var input terminalruntime.OutputWait
		if err := rpccall.DecodeRequest(request, &input); err != nil {
			return bad(err)
		}
		return func(ctx context.Context) coreprotocol.Response {
			ctx, cancel := context.WithCancel(ctx)
			defer cancel()
			if a.ctx != nil {
				stop := context.AfterFunc(a.ctx, cancel)
				defer stop()
			}
			value, err := terminals.WaitOutput(ctx, controller, input)
			return ok(wire(value), err)
		}, true
	case coreprotocol.TerminalRows:
		var input coreprotocol.TerminalRowsRequest
		if err := rpccall.DecodeRequest(request, &input); err != nil {
			return bad(err)
		}
		return func(context.Context) coreprotocol.Response {
			if err := terminals.CheckViewer(input.ID, controller); err != nil {
				return ok(wire(coreprotocol.Empty{}), err)
			}
			value, err := terminals.Rows(input.ID, terminalvt.RowRequest{Start: input.Start, Count: input.Count, ViewportStart: input.ViewportStart, HistoryEpoch: input.HistoryEpoch, HistoryBase: input.HistoryBase})
			return ok(wire(value), err)
		}, true
	case coreprotocol.TerminalControl, coreprotocol.TerminalClose:
		var input coreprotocol.TerminalIDRequest
		if err := rpccall.DecodeRequest(request, &input); err != nil {
			return bad(err)
		}
		return func(context.Context) coreprotocol.Response {
			if request.Method == coreprotocol.TerminalControl {
				acquire := terminals.Acquire
				if input.TakeOver {
					acquire = terminals.TakeOver
				}
				value, err := acquire(input.ID, controller)
				// A window that closed without detaching keeps its session for
				// the reconnect grace. Typing in another window must not wait
				// for it; a plain claim keeps an absent controller's lease.
				if errors.Is(err, terminalruntime.ErrControl) && input.FromAbsent && a.runtime != nil {
					if holder, held := terminals.Controller(input.ID); held && holder != controller && a.runtime.ownerAway(coreprotocol.Owner{ClientID: holder.ClientID, Epoch: holder.Epoch}) {
						value, err = terminals.TakeOverFrom(input.ID, holder, controller)
					}
				}
				return ok(wire(value), err)
			}
			if err := terminals.CheckViewer(input.ID, controller); err != nil {
				return ok(wire(coreprotocol.Empty{}), err)
			}
			terminals.Close(input.ID)
			return ok(wire(coreprotocol.Empty{}), nil)
		}, true
	case coreprotocol.TerminalRelease:
		var input terminalruntime.Lease
		if err := rpccall.DecodeRequest(request, &input); err != nil {
			return bad(err)
		}
		if input.Owner != controller {
			return bad(terminalruntime.ErrControl)
		}
		return func(context.Context) coreprotocol.Response {
			return ok(wire(coreprotocol.Empty{}), terminals.Release(input))
		}, true
	case coreprotocol.TerminalInput:
		var input coreprotocol.TerminalInputRequest
		if err := rpccall.DecodeRequest(request, &input); err != nil {
			return bad(err)
		}
		if input.Lease.Owner != controller {
			return bad(terminalruntime.ErrControl)
		}
		return func(context.Context) coreprotocol.Response {
			var err error
			switch input.Kind {
			case "text":
				switch {
				case input.Text != "" && len(input.Data) != 0:
					err = usertext.InputError("Use text or data, not both.")
				case input.Text != "":
					err = terminals.Input(input.Lease, []byte(input.Text))
				default:
					err = terminals.Input(input.Lease, input.Data)
				}
			case "sequence":
				steps := make([]terminalruntime.Input, 0, len(input.Parts))
				for _, part := range input.Parts {
					data := part.Data
					if part.Text != "" {
						if len(data) != 0 || part.Kind != "text" {
							return ok(wire(coreprotocol.Empty{}), usertext.InputError("Use text for typed words, or data for bytes."))
						}
						data = []byte(part.Text)
					}
					steps = append(steps, terminalruntime.Input{Kind: part.Kind, Data: data, Key: part.Key})
				}
				err = terminals.InputSequence(input.Lease, steps)
			case "key":
				err = terminals.Key(input.Lease, input.Key)
			case "mouse":
				err = terminals.Mouse(input.Lease, input.Mouse)
			case "paste":
				err = terminals.Paste(input.Lease, input.Data)
			case "rename":
				err = terminals.Rename(input.Lease, string(input.Data))
			case "clear":
				err = terminals.Clear(input.Lease)
			case "focus":
				err = terminals.Focus(input.Lease, input.Focused)
			default:
				err = fmt.Errorf("invalid terminal input kind %q: use text, key, paste, mouse, focus, rename, clear or sequence", input.Kind)
			}
			return ok(wire(coreprotocol.Empty{}), err)
		}, true
	case coreprotocol.TerminalResize:
		var input coreprotocol.TerminalResizeRequest
		if err := rpccall.DecodeRequest(request, &input); err != nil {
			return bad(err)
		}
		if input.Lease.Owner != controller {
			return bad(terminalruntime.ErrControl)
		}
		return func(context.Context) coreprotocol.Response {
			return ok(wire(coreprotocol.Empty{}), terminals.Resize(input.Lease, input.Cols, input.Rows))
		}, true
	}
	return nil, false
}

// terminalMethod selects the terminal lane; every other resource effect keeps
// the document lane's admission order.
func terminalMethod(method string) bool {
	switch method {
	case coreprotocol.TerminalList, coreprotocol.TerminalCreate, coreprotocol.TerminalRows, coreprotocol.TerminalOutput, coreprotocol.TerminalWait, coreprotocol.TerminalStatus, coreprotocol.TerminalProcess, coreprotocol.TerminalControl,
		coreprotocol.TerminalRelease, coreprotocol.TerminalInput, coreprotocol.TerminalResize, coreprotocol.TerminalClose:
		return true
	}
	return false
}

// Apply resource publication on the actor, after the worker's effect completes.
// Silent PTY creation and explicit close emit no synchronous manager event, so
// RPC and semantic control invalidate inventory through this same owner.
func (a *actor) applyResource(request coreprotocol.Request, result coreprotocol.Response) {
	if result.Error != nil {
		return
	}
	var id string
	switch request.Method {
	case coreprotocol.TerminalCreate:
		var info terminalruntime.Info
		if decode(result.Payload, &info) == nil {
			id = info.ID
		}
	case coreprotocol.TerminalClose:
		var input coreprotocol.TerminalIDRequest
		if rpccall.DecodeRequest(request, &input) == nil {
			id = input.ID
			a.releaseTerminalViews(id)
		}
	}
	if id != "" {
		a.broadcast(coreprotocol.Change{Terminals: []string{id}})
	}
}

// releaseTerminalViews drops what each connection keeps for a closed terminal.
// A peer may have unmounted before the close, with no producer left to observe
// the removal and release the cached grid.
func (a *actor) releaseTerminalViews(id string) {
	for client := range a.subscribers {
		client.topicMu.Lock()
		client.stopResourceTopic(a.id + "/terminal/" + id)
		client.stopResourceTopic(a.id + "/input/" + id)
		delete(client.terminalViews, a.id+"/"+id)
		client.topicMu.Unlock()
	}
}

// stopResourceTopic interrupts only the current claim. Caller holds topicMu.
func (c *Connection) stopResourceTopic(key string) {
	if cancel := c.topicCancel[key]; cancel != nil {
		cancel()
	}
}

func resourceMutation(method string) bool {
	switch method {
	case coreprotocol.DocumentEditorConfig, coreprotocol.DocumentRead, coreprotocol.DocumentSync, coreprotocol.TerminalList, coreprotocol.TerminalRows, coreprotocol.TerminalOutput, coreprotocol.TerminalWait, coreprotocol.TerminalStatus:
		return false
	case coreprotocol.DocumentOpen, coreprotocol.DocumentOpenUnsaved, coreprotocol.DocumentCreateUntitled, coreprotocol.DocumentOpenUntitled, coreprotocol.DocumentSaveUntitled, coreprotocol.DocumentReviewUntitled,
		coreprotocol.DocumentClose, coreprotocol.DocumentFormat, coreprotocol.DocumentEdit, coreprotocol.DocumentUndo, coreprotocol.DocumentRedo, coreprotocol.DocumentSave, coreprotocol.DocumentReload, coreprotocol.ProjectFormat,
		coreprotocol.TerminalCreate, coreprotocol.TerminalProcess, coreprotocol.TerminalControl, coreprotocol.TerminalRelease, coreprotocol.TerminalInput, coreprotocol.TerminalResize, coreprotocol.TerminalClose:
		return true
	}
	return false
}
