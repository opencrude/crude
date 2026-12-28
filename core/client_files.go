package core

import (
	"crude/workspace/folderkind"

	"context"
	"errors"
	"os"
	"path/filepath"

	"crude/core/coreprotocol"
	"crude/core/internal/rpccall"
	"crude/types/usertext"
	"crude/workspace/pathbrowse"
)

// externalReadPath is deliberately distinct from project authority. Only an
// explicit absolute same-user read request may use it; no symlink is followed.
func externalReadPath(path string) (string, error) {
	if !filepath.IsAbs(path) {
		return "", errors.New("external read requires an absolute path")
	}
	path = filepath.Clean(path)
	return workspaceFilePath(filepath.VolumeName(path)+string(filepath.Separator), path, false)
}

func browseClientDirectory(ctx context.Context, root, path string, external bool) ([]coreprotocol.ClientDirectoryEntry, error) {
	var err error
	if external {
		path, err = externalReadPath(path)
	} else {
		path, err = workspaceFilePath(root, path, false)
	}
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return nil, err
	}
	out := make([]coreprotocol.ClientDirectoryEntry, 0, len(entries))
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		info, err := entry.Info()
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, os.ErrPermission) {
			// A vanished or inaccessible sibling cannot hide the rest of the
			// folder. Retain the name on denial so opening it can explain why.
			if errors.Is(err, os.ErrPermission) {
				out = append(out, coreprotocol.ClientDirectoryEntry{Name: entry.Name(), Path: filepath.Join(path, entry.Name()), IsDir: entry.IsDir(), IsSymlink: entry.Type()&os.ModeSymlink != 0})
			}
			continue
		}
		if err != nil {
			return nil, err
		}
		item := coreprotocol.ClientDirectoryEntry{
			Name: entry.Name(), Path: filepath.Join(path, entry.Name()),
			IsDir: info.IsDir(), IsSymlink: info.Mode()&os.ModeSymlink != 0, ModTime: info.ModTime(),
		}
		if !item.IsDir {
			item.Size = info.Size()
		}
		out = append(out, item)
	}
	// Reject a directory replaced by a link during enumeration.
	if external {
		_, err = externalReadPath(path)
	} else {
		_, err = workspaceFilePath(root, path, false)
	}
	return out, err
}

// prepareClientFiles is a typed worker hook; the actor captures only its root.
// External methods rely on the transport's authenticated same-user authority,
// never on a project path silently escalating out of the workspace.
func (a *actor) prepareClientFiles(request coreprotocol.Request) (func(context.Context) coreprotocol.Response, bool) {
	switch request.Method {
	case coreprotocol.ClientFilesBrowse, coreprotocol.ClientFilesBrowseExternal, coreprotocol.ClientFilesCatalogExternal, coreprotocol.ClientFilesReadExternal, coreprotocol.ClientFilesResolve,
		coreprotocol.ClientFilesReadRange, coreprotocol.ClientFilesSplice, coreprotocol.ClientFilesPDF:
	default:
		return nil, false
	}
	root := a.ws.RootPath
	watch, listings := a.fileWatch, a.listings
	return func(ctx context.Context) coreprotocol.Response {
		if err := ctx.Err(); err != nil {
			return rpccall.FaultOf(request, "cancelled", err)
		}
		var value coreprotocol.Value
		var err error
		switch request.Method {
		case coreprotocol.ClientFilesResolve:
			var in coreprotocol.FilePathRequest
			if err := rpccall.DecodeRequest(request, &in); err != nil || !filepath.IsAbs(in.Path) {
				return rpccall.FaultOf(request, "invalid_request", usertext.InputError("Enter the full path on the host."))
			}
			// Only an explicitly submitted path follows links. Return the final
			// name for the normal no-follow file and directory owners.
			path, err := filepath.EvalSymlinks(in.Path)
			if err != nil {
				return rpccall.FaultOf(request, "path_unavailable", usertext.InputError(usertext.ReasonOr(err, "Check the path and its permissions.")))
			}
			info, err := os.Lstat(path)
			if err != nil || (!info.IsDir() && !info.Mode().IsRegular()) {
				return rpccall.FaultOf(request, "path_unavailable", usertext.InputError("Choose a regular file or a folder."))
			}
			return rpccall.RespondValue(request, &coreprotocol.ClientDirectoryEntry{Path: path, Name: info.Name(), IsDir: info.IsDir()})
		case coreprotocol.ClientFilesCatalogExternal:
			var in coreprotocol.ClientCatalogRequest
			if err := rpccall.DecodeRequest(request, &in); err != nil {
				return rpccall.FaultOf(request, "invalid_request", err)
			}
			path, pathErr := externalReadPath(in.Root)
			if pathErr != nil {
				return rpccall.FaultOf(request, "files_failed", pathErr)
			}
			catalog, scanErr := pathbrowse.ScanPickerPaths(ctx, path, in.IncludeHidden)
			if scanErr != nil {
				return rpccall.FaultOf(request, "files_failed", scanErr)
			}
			if _, err := externalReadPath(path); err != nil {
				return rpccall.FaultOf(request, "files_failed", err)
			}
			value, err = wired(catalog, nil)
		case coreprotocol.ClientFilesReadRange:
			var in coreprotocol.FileRangeRequest
			if err := rpccall.DecodeRequest(request, &in); err != nil {
				return rpccall.FaultOf(request, "invalid_request", err)
			}
			value, err = wired(readFileRange(ctx, root, in))
		case coreprotocol.ClientFilesPDF:
			var in coreprotocol.PDFRequest
			if err := rpccall.DecodeRequest(request, &in); err != nil {
				return rpccall.FaultOf(request, "invalid_request", err)
			}
			value, err = wired(a.runtime.readPDF(ctx, root, in))
		case coreprotocol.ClientFilesSplice:
			var in coreprotocol.FileSpliceRequest
			if err := rpccall.DecodeRequest(request, &in); err != nil {
				return rpccall.FaultOf(request, "invalid_request", err)
			}
			value, err = wired(spliceFile(ctx, root, in))
		case coreprotocol.ClientFilesReadExternal:
			var in coreprotocol.FileReadRequest
			if err := rpccall.DecodeRequest(request, &in); err != nil {
				return rpccall.FaultOf(request, "invalid_request", err)
			}
			in.Path, err = externalReadPath(in.Path)
			if err == nil {
				value, err = wired(readFileChunk(ctx, filepath.VolumeName(in.Path)+string(filepath.Separator), in))
			}
		default:
			var in coreprotocol.FilePathRequest
			if err := rpccall.DecodeRequest(request, &in); err != nil {
				return rpccall.FaultOf(request, "invalid_request", err)
			}
			if request.Method == coreprotocol.ClientFilesBrowse {
				path, checkErr := workspaceFilePath(root, in.Path, false)
				if checkErr != nil {
					return rpccall.FaultOf(request, "files_failed", checkErr)
				}
				value, err = wiredList[coreprotocol.ClientDirectoryEntries](listings.Browse(ctx, request.Owner, path, watch.Observe))
			} else {
				entries, readErr := browseClientDirectory(ctx, root, in.Path, true)
				value, err = wired(coreprotocol.ExternalDirectory{Entries: entries, Drives: pathbrowse.Drives(), Places: folderkind.Places()}, readErr)
			}
		}
		if err != nil {
			if fault, ok := errors.AsType[*coreprotocol.Fault](err); ok {
				return coreprotocol.Response{ID: request.ID, Error: fault}
			}
			if request.Method == coreprotocol.ClientFilesReadRange && errors.Is(err, os.ErrNotExist) {
				return rpccall.FaultOf(request, coreprotocol.FaultFileNotFound, usertext.InputError("The file no longer exists."))
			}
			if request.Method == coreprotocol.ClientFilesSplice || request.Method == coreprotocol.ClientFilesReadRange {
				reason := usertext.Reason(err)
				if errors.Is(err, os.ErrNotExist) {
					// Keep the reason across the connection, as a bulk read
					// does: a missing file offers Go to File, not an error.
					if reason == "" {
						reason = "The file no longer exists."
					}
					return rpccall.FaultOf(request, coreprotocol.FaultFileNotFound, usertext.InputError(reason))
				}
				if reason != "" {
					return rpccall.FaultOf(request, coreprotocol.FaultOpenFile, usertext.InputError(reason))
				}
			}
			return rpccall.FaultOf(request, "files_failed", err)
		}
		return rpccall.RespondValue(request, value)
	}, true
}
