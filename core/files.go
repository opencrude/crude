package core

import (
	"context"
	"crude/types/usertext"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"crude/workspace/fileops"
	"crude/workspace/livedoc"
	"crude/workspace/pathbrowse"
	"crude/workspace/projectstore"

	"crude/core/coreprotocol"
	"crude/core/internal/rpccall"
	"crude/core/projectpath"
	"crude/workspace/fileio"
)

// workspaceFilePath rejects escape and every symlink component, including the
// root's parents. Missing suffixes are allowed only for creation destinations.
func workspaceFilePath(root, path string, missing bool) (string, error) {
	if path == "" {
		path = root
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(root, path)
	}
	path = filepath.Clean(path)
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", errors.New("path escapes workspace")
	}
	for p := path; ; p = filepath.Dir(p) {
		info, e := os.Lstat(p)
		if e != nil {
			if !missing || !os.IsNotExist(e) {
				return "", e
			}
		} else if info.Mode()&os.ModeSymlink != 0 {
			return "", errors.New("symlink paths are not allowed")
		}
		if p == filepath.Dir(p) {
			break
		}
	}
	return path, nil
}

// workspaceEntryPath is workspaceFilePath for an operation on the entry itself.
// Only its folder must be free of links: renaming or deleting a link, or
// refusing its name to a new entry, never touches what the link names.
func workspaceEntryPath(root, path string, missing bool) (string, error) {
	if path == "" {
		path = root
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(root, path)
	}
	path = filepath.Clean(path)
	if path == filepath.Clean(root) {
		return workspaceFilePath(root, path, missing)
	}
	if _, err := workspaceFilePath(root, filepath.Dir(path), missing); err != nil {
		return "", err
	}
	if _, err := os.Lstat(path); err != nil && (!missing || !os.IsNotExist(err)) {
		return "", err
	}
	return path, nil
}

func readFileChunk(ctx context.Context, root string, in coreprotocol.FileReadRequest) (coreprotocol.FileChunk, error) {
	var out coreprotocol.FileChunk
	if in.Offset != 0 || in.Digest != "" || in.Limit < 0 || in.Limit > coreprotocol.MaxFileChunk {
		return out, errors.New("file reads are complete snapshots; continuation is not supported")
	}
	f, err := openCheckedFile(root, in.Path, coreprotocol.MaxFileRead)
	if err != nil {
		return out, err
	}
	defer func() { _ = f.Close() }()
	hash := sha256.New()
	var data []byte
	buf := make([]byte, 32<<10)
	for {
		if err = ctx.Err(); err != nil {
			return out, err
		}
		n, e := f.Read(buf)
		if n > 0 {
			if len(data)+n > coreprotocol.MaxFileRead {
				return out, errors.New("file exceeds 64 MiB")
			}
			_, _ = hash.Write(buf[:n])
			data = append(data, buf[:n]...)
		}
		if e == io.EOF {
			break
		}
		if e != nil {
			return out, e
		}
	}
	if err = f.verify(); err != nil {
		return out, err
	}
	if int64(len(data)) != f.before.Size() {
		return out, errors.New("file changed during read")
	}
	digest := hex.EncodeToString(hash.Sum(nil))
	return coreprotocol.FileChunk{Path: f.path, NextOffset: int64(len(data)), Total: int64(len(data)), Digest: digest, Data: data, EOF: true}, nil
}

// prepareFiles captures services/root on the actor; workers never traverse mutable
// workspace session maps or carry SQL handles. The actor lifetime joins workers.
func (a *actor) prepareFiles(request coreprotocol.Request) (func(context.Context) coreprotocol.Response, bool) {
	return a.prepareFilesAtRoot(request, a.ws.RootPath, "")
}

func (a *actor) prepareFilesAtRoot(request coreprotocol.Request, root, executionID string) (func(context.Context) coreprotocol.Response, bool) {
	if root == a.ws.RootPath {
		if run, known := a.prepareHistorySafety(request); known {
			return run, true
		}
		if run, known := a.prepareWorkspaceData(request); known {
			return run, true
		}
		if run, known := a.prepareOpenWork(request); known {
			return run, true
		}
	}
	ops, store, history := a.ws.FileOps, a.ws.LocalHistory, a.ws.HistoryService
	if root != a.ws.RootPath {
		ops = fileops.New(root, a.ws.Logger)
	}
	documents := a.ws.LiveDocuments
	executions := a.ws.Executions
	progress := func(text string) {
		if a.progress != nil {
			a.progress(request.Owner, coreprotocol.Progress{RequestID: request.ID, Text: text})
		}
	}
	bad := func(code string, err error) (func(context.Context) coreprotocol.Response, bool) {
		return func(context.Context) coreprotocol.Response { return rpccall.FaultOf(request, code, err) }, true
	}
	work := func(fn func(context.Context) (coreprotocol.Value, error)) (func(context.Context) coreprotocol.Response, bool) {
		return func(ctx context.Context) coreprotocol.Response {
			if err := ctx.Err(); err != nil {
				return rpccall.FaultOf(request, "cancelled", err)
			}
			value, err := fn(ctx)
			if err != nil {
				if fault, ok := errors.AsType[*coreprotocol.Fault](err); ok {
					return coreprotocol.Response{ID: request.ID, Error: fault}
				}
				return rpccall.FaultOf(request, "files_failed", err)
			}
			return rpccall.RespondValue(request, value)
		}, true
	}
	switch request.Method {
	case coreprotocol.FilesImport:
		if root != a.ws.RootPath || documents == nil || a.runtime == nil || a.runtime.uploads == nil {
			return bad("unavailable", errors.New("workspace import is unavailable"))
		}
		var in coreprotocol.FileImportRequest
		if err := rpccall.DecodeRequest(request, &in); err != nil {
			return bad("invalid_request", err)
		}
		uploads := a.runtime.uploads
		return work(func(ctx context.Context) (coreprotocol.Value, error) {
			data, err := uploads.takeWorkspaceFile(uploadOwner{request.Owner, request.WorkspaceID}, in)
			if err != nil {
				return nil, err
			}
			if err := projectpath.ValidateFileName(in.Name); err != nil || !filepath.IsLocal(in.Name) || strings.Contains(in.Name, ":") {
				return nil, errors.New("choose a valid file name")
			}
			dir, err := workspaceFilePath(root, in.Directory, false)
			if err != nil {
				return nil, err
			}
			target := filepath.Join(dir, in.Name)
			rel, err := filepath.Rel(root, target)
			if err != nil || !filepath.IsLocal(rel) {
				return nil, errors.New("choose a folder in the workspace")
			}
			for part := range strings.SplitSeq(filepath.ToSlash(rel), "/") {
				if strings.EqualFold(strings.TrimRight(part, ". "), ".git") {
					return nil, errors.New("choose a folder outside Git metadata")
				}
			}
			before, err := fileops.AbsentPreimage(target)
			if err != nil {
				return nil, err
			}
			result := documents.MutateFiles(ctx, fileops.OpCopy, []string{target}, nil, func() fileops.ResultMsg {
				unlock, ok := fileio.TryLockMutation()
				if !ok {
					return fileops.ResultMsg{Err: errors.New("another file change is in progress")}
				}
				defer unlock()
				err := fileio.WriteAtomicNewChecked(target, data, 0600, func() error {
					if err := ctx.Err(); err != nil {
						return err
					}
					return before.CheckAbsent()
				})
				return fileops.ResultMsg{Op: fileops.OpCopy, Path: target, NewPath: target, Err: err}
			})
			if result.Err != nil {
				return nil, result.Err
			}
			return wire(coreprotocol.FileOperationResult{Op: result.Op, Path: target, NewPath: target}), nil
		})
	case coreprotocol.FilesBrowse:
		var in coreprotocol.FilePathRequest
		if err := rpccall.DecodeRequest(request, &in); err != nil {
			return bad("invalid_request", err)
		}
		return work(func(ctx context.Context) (coreprotocol.Value, error) {
			path, err := workspaceFilePath(root, in.Path, false)
			if err != nil {
				return nil, err
			}
			return wired(pathbrowse.ReadDirectory(path))
		})
	case coreprotocol.FilesCatalog:
		var in coreprotocol.FileCatalogRequest
		if err := rpccall.DecodeRequest(request, &in); err != nil {
			return bad("invalid_request", err)
		}
		return work(func(ctx context.Context) (coreprotocol.Value, error) {
			if _, err := workspaceFilePath(root, root, false); err != nil {
				return nil, err
			}
			return wired(livedoc.CatalogExecutionFiles(ctx, executions, root, in.ExecutionID, pathbrowse.Request{Root: root, DirectoriesOnly: in.DirectoriesOnly, IncludeHidden: in.IncludeHidden}))
		})
	case coreprotocol.FilesRead:
		var in coreprotocol.FileReadRequest
		if err := rpccall.DecodeRequest(request, &in); err != nil {
			return bad("invalid_request", err)
		}
		return work(func(ctx context.Context) (coreprotocol.Value, error) { return wired(readFileChunk(ctx, root, in)) })
	case coreprotocol.FilesSearch:
		var in coreprotocol.FileSearchRequest
		if err := rpccall.DecodeRequest(request, &in); err != nil {
			return bad("invalid_request", err)
		}
		// Cancellation is request-owned; never call global ProjectSearch.Begin/Cancel.
		return work(func(ctx context.Context) (coreprotocol.Value, error) {
			if _, err := workspaceFilePath(root, root, false); err != nil {
				return nil, err
			}
			matches, err := fileio.SearchProjectWithin(ctx, root, in.Query, in.Options, rpccall.MaxResultBytes)
			return wire(coreprotocol.PackSearchMatches(matches)), err
		})
	case coreprotocol.FilesCreate, coreprotocol.FilesCreateFolder, coreprotocol.FilesRename, coreprotocol.FilesCopy, coreprotocol.FilesDelete, coreprotocol.FilesEdit:
		if ops == nil {
			return bad("unavailable", errors.New("workspace file operations unavailable"))
		}
		var keepBeforeDelete func(context.Context, string) error
		if request.Method == coreprotocol.FilesDelete {
			switch {
			case root == a.ws.RootPath && history != nil:
				keepBeforeDelete = history.KeepBeforeDelete
			case !a.ws.EffectiveAppSettings().LocalHistory.EnabledValue():
				// History is off. Do not open a checkout store.
			case root == a.ws.RootPath:
				return bad(coreprotocol.FaultBackupUnavailable, errors.New("workspace Local History store is unavailable"))
			default:
				executionHistory := a.ws.ExecutionHistory
				keepBeforeDelete = func(ctx context.Context, path string) error {
					store, actual, err := executionHistory(executionID)
					if err != nil {
						return fmt.Errorf("could not open Local History for this checkout. Check storage permissions: %w", err)
					}
					if actual != root {
						return errors.New("the checkout for this safety copy changed. Check the execution before deleting")
					}
					return store.KeepBeforeDelete(ctx, path)
				}
			}
		}
		var in coreprotocol.FilePathRequest
		var edits coreprotocol.FileEditsRequest
		if request.Method == coreprotocol.FilesEdit {
			if err := rpccall.DecodeRequest(request, &edits); err != nil {
				return bad("invalid_request", err)
			}
		} else if err := rpccall.DecodeRequest(request, &in); err != nil {
			return bad("invalid_request", err)
		}
		return work(func(ctx context.Context) (coreprotocol.Value, error) {
			var result fileops.ResultMsg
			if request.Method == coreprotocol.FilesEdit {
				for i := range edits.Edits {
					path, err := workspaceFilePath(root, edits.Edits[i].Path, false)
					if err != nil {
						return nil, err
					}
					edits.Edits[i].Path = path
				}
				if documents == nil {
					return nil, errors.New("shared document authority unavailable")
				}
				result = documents.MutateFiles(ctx, fileops.OpApplyEdit, nil, edits.Edits, func() fileops.ResultMsg { return ops.ApplyWorkspaceEdit(edits.Edits) })
			} else {
				path, err := workspaceEntryPath(root, in.Path, request.Method == coreprotocol.FilesCreate || request.Method == coreprotocol.FilesCreateFolder)
				if err != nil {
					return nil, err
				}
				if path == root {
					return nil, errors.New("workspace root mutation forbidden")
				}
				switch request.Method {
				case coreprotocol.FilesCreate:
					if documents == nil {
						return nil, errors.New("shared document authority unavailable")
					}
					result = documents.MutateFiles(ctx, fileops.OpCreate, []string{path}, nil, func() fileops.ResultMsg { return ops.CreateFile(path) })
				case coreprotocol.FilesCreateFolder:
					result = ops.CreateFolder(path)
				case coreprotocol.FilesDelete:
					if documents == nil {
						return nil, errors.New("shared document authority unavailable")
					}
					if keepBeforeDelete != nil {
						progress("Keeping safety copy of")
						if err := keepBeforeDelete(ctx, path); err != nil {
							return nil, coreprotocol.NewFault(coreprotocol.FaultBackupUnavailable, err)
						}
					}
					progress("Checking saved files in")
					result = documents.MutateFiles(ctx, fileops.OpDelete, []string{path}, nil, func() fileops.ResultMsg {
						progress("Deleting")
						return ops.DeletePath(path)
					})
				case coreprotocol.FilesCopy:
					target, err := workspaceEntryPath(root, in.NewPath, true)
					if err != nil {
						return nil, err
					}
					if target == root {
						return nil, errors.New("workspace root mutation forbidden")
					}
					if documents == nil {
						return nil, errors.New("shared document authority unavailable")
					}
					result = documents.MutateFiles(ctx, fileops.OpCopy, []string{target}, nil, func() fileops.ResultMsg { return ops.CopyPath(path, target) })
				case coreprotocol.FilesRename:
					target, err := workspaceEntryPath(root, in.NewPath, true)
					if err != nil {
						return nil, err
					}
					if target == root {
						return nil, errors.New("workspace root mutation forbidden")
					}
					if documents == nil {
						return nil, errors.New("shared document authority unavailable")
					}
					result = documents.MutateFiles(ctx, fileops.OpRename, []string{path, target}, nil, func() fileops.ResultMsg { return ops.RenamePath(path, target) })
				}
			}
			out := coreprotocol.FileOperationResult{Op: result.Op, Path: result.Path, OldPath: result.OldPath, NewPath: result.NewPath, IsDir: result.IsDir, Detail: result.Detail}
			if result.Err != nil {
				out.Error = coreprotocol.NewFault("", result.Err)
			}
			return wire(out), nil
		})
	case coreprotocol.SavedWorkspaces:
		if err := rpccall.DecodeRequest(request, &coreprotocol.Empty{}); err != nil {
			return bad("invalid_request", err)
		}
		return work(func(ctx context.Context) (coreprotocol.Value, error) {
			return wiredList[coreprotocol.WorkspaceInfos](projectstore.List(ctx))
		})
	case coreprotocol.SavedWorkspaceActivity:
		if err := rpccall.DecodeRequest(request, &coreprotocol.Empty{}); err != nil {
			return bad("invalid_request", err)
		}
		runtime := a.runtime
		if runtime == nil {
			return bad("unavailable", errors.New("workspace activity is unavailable"))
		}
		return work(func(ctx context.Context) (coreprotocol.Value, error) {
			return wire(runtime.savedWorkspaceActivity(ctx)), ctx.Err()
		})
	case coreprotocol.SavedWorkspaceResources:
		var in coreprotocol.WorkspaceResourcesRequest
		if err := rpccall.DecodeRequest(request, &in); err != nil {
			return bad("invalid_request", err)
		}
		runtime := a.runtime
		if runtime == nil || in.Root == "" || in.ID != projectstore.ID(in.Root) {
			return bad("invalid_request", usertext.InputError("Select the workspace again."))
		}
		return work(func(ctx context.Context) (coreprotocol.Value, error) {
			var out coreprotocol.WorkspaceResources
			for _, target := range runtime.actors() {
				if target.ws.RootPath == in.Root {
					err := target.inspect(ctx, func() {
						out.Items = target.ws.RecentResources()
					})
					return wire(out), err
				}
			}
			// A cold workspace has no live resources. Do not start it.
			return wire(out), ctx.Err()
		})
	case coreprotocol.HistoryAgentReceipts:
		var in coreprotocol.AgentReceiptRequest
		if err := rpccall.DecodeRequest(request, &in); err != nil {
			return bad("invalid_request", err)
		}
		return work(func(ctx context.Context) (coreprotocol.Value, error) {
			if store == nil {
				return nil, errors.New("local history is unavailable")
			}
			page, err := store.AgentReceipts(ctx, in.Query)
			return wire(coreprotocol.AgentReceiptResult{Page: page}), err
		})
	case coreprotocol.HistoryEvents:
		var in coreprotocol.HistoryEventsRequest
		if err := rpccall.DecodeRequest(request, &in); err != nil {
			return bad("invalid_request", err)
		}
		board := a.ws.Collaboration
		return work(func(ctx context.Context) (coreprotocol.Value, error) {
			if store == nil {
				return nil, errors.New("local history is unavailable")
			}
			events, err := store.Events(ctx, in.Path)
			if err == nil && board != nil {
				names := make(map[string]string)
				for _, event := range events {
					for _, id := range event.AgentIDs {
						names[id] = ""
					}
				}
				// Missing labels must not prevent a user from reading the file evidence.
				if board.HistoryNames(ctx, names) == nil {
					for i, event := range events {
						for _, id := range event.AgentIDs {
							events[i].AgentNames = append(events[i].AgentNames, names[id])
						}
					}
				}
			}
			return wire(coreprotocol.HistoryEventsResult{Events: events}), err
		})
	case coreprotocol.HistoryEventChanges:
		var in coreprotocol.HistoryEventChangesRequest
		if err := rpccall.DecodeRequest(request, &in); err != nil {
			return bad("invalid_request", err)
		}
		return work(func(ctx context.Context) (coreprotocol.Value, error) {
			if store == nil {
				return nil, errors.New("local history is unavailable")
			}
			page, err := store.EventChanges(ctx, in.Query)
			return wire(coreprotocol.HistoryEventChangesResult{Page: page}), err
		})
	case coreprotocol.HistoryTimeline, coreprotocol.HistoryFile:
		if store == nil {
			return bad("unavailable", errors.New("local history unavailable"))
		}
		var in coreprotocol.HistoryListRequest
		if err := rpccall.DecodeRequest(request, &in); err != nil {
			return bad("invalid_request", err)
		}
		if in.Limit <= 0 || in.Limit > 1000 {
			in.Limit = 1000
		}
		return work(func(context.Context) (coreprotocol.Value, error) {
			if request.Method == coreprotocol.HistoryFile {
				return wiredList[coreprotocol.SnapshotRecords](store.FileHistory(in.Path, in.Limit))
			}
			return wiredList[coreprotocol.SnapshotRecords](store.Timeline(in.Limit))
		})
	case coreprotocol.HistoryStats:
		if store == nil {
			return bad("unavailable", errors.New("local history unavailable"))
		}
		if err := rpccall.DecodeRequest(request, &coreprotocol.Empty{}); err != nil {
			return bad("invalid_request", err)
		}
		return work(func(context.Context) (coreprotocol.Value, error) { return wired(store.Stats()) })
	case coreprotocol.HistoryPlan, coreprotocol.HistoryPlanPaths, coreprotocol.HistoryPlanMessage, coreprotocol.HistoryPlanAgent:
		if store == nil {
			return bad("unavailable", errors.New("local history unavailable"))
		}
		var in coreprotocol.HistoryPlanRequest
		if err := rpccall.DecodeRequest(request, &in); err != nil {
			return bad("invalid_request", err)
		}
		return work(func(ctx context.Context) (coreprotocol.Value, error) {
			switch request.Method {
			case coreprotocol.HistoryPlanPaths:
				return wired(store.PlanRestorePaths(ctx, in.SnapshotID, in.Options, in.Paths))
			case coreprotocol.HistoryPlanMessage:
				if history == nil {
					return nil, errors.New("history lifecycle service unavailable")
				}
				return wired(history.PlanMessageRestore(ctx, in.SessionID, in.MessageID))
			case coreprotocol.HistoryPlanAgent:
				if history == nil {
					return nil, errors.New("history lifecycle service unavailable")
				}
				return wired(history.PlanAgentRestore(ctx, in.SessionID, in.MessageID, in.AgentID))
			default:
				return wired(store.PlanRestore(ctx, in.SnapshotID, in.Options))
			}
		})
	case coreprotocol.HistoryVerify:
		if store == nil {
			return bad("unavailable", errors.New("local history unavailable"))
		}
		var in coreprotocol.HistoryVerifyRequest
		if err := rpccall.DecodeRequest(request, &in); err != nil {
			return bad("invalid_request", err)
		}
		return work(func(ctx context.Context) (coreprotocol.Value, error) {
			if in.SnapshotID == "" {
				return wire(coreprotocol.Empty{}), store.VerifyAll(ctx)
			}
			return wire(coreprotocol.Empty{}), store.Verify(ctx, in.SnapshotID)
		})
	case coreprotocol.HistoryPrune:
		if store == nil {
			return bad("unavailable", errors.New("local history unavailable"))
		}
		var in coreprotocol.HistoryPruneRequest
		if err := rpccall.DecodeRequest(request, &in); err != nil {
			return bad("invalid_request", err)
		}
		return work(func(ctx context.Context) (coreprotocol.Value, error) { return store.Prune(ctx, in.Policy) })
	case coreprotocol.HistoryCapture:
		if store == nil {
			return bad("unavailable", errors.New("local history unavailable"))
		}
		var in coreprotocol.HistoryCaptureRequest
		if err := rpccall.DecodeRequest(request, &in); err != nil {
			return bad("invalid_request", err)
		}
		return work(func(ctx context.Context) (coreprotocol.Value, error) { return wired(store.Snapshot(ctx, in.Options)) })
	}
	return nil, false
}

func filesMutation(method string) bool {
	switch method {
	case coreprotocol.FilesImport, coreprotocol.FilesCreate, coreprotocol.FilesCreateFolder, coreprotocol.FilesRename, coreprotocol.FilesCopy, coreprotocol.FilesDelete, coreprotocol.FilesEdit, coreprotocol.HistoryPrune, coreprotocol.HistoryCapture, coreprotocol.HistoryPlan, coreprotocol.HistoryPlanPaths, coreprotocol.HistoryPlanMessage, coreprotocol.HistoryPlanAgent, coreprotocol.HistorySafetyChange, coreprotocol.WorkspaceCleanup:
		return true
	}
	return false
}
