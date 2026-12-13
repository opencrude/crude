package core

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"crude/core/coreprotocol"
	"crude/core/internal/rpccall"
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
		if err != nil {
			return nil, err
		}
		out = append(out, coreprotocol.ClientDirectoryEntry{
			Name: entry.Name(), Path: filepath.Join(path, entry.Name()),
			IsDir: info.IsDir(), IsSymlink: info.Mode()&os.ModeSymlink != 0, ModTime: info.ModTime(),
		})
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
	case coreprotocol.ClientFilesBrowse, coreprotocol.ClientFilesBrowseExternal, coreprotocol.ClientFilesCatalogExternal, coreprotocol.ClientFilesReadExternal:
	default:
		return nil, false
	}
	root := a.ws.RootPath
	watch := a.fileWatch
	return func(ctx context.Context) coreprotocol.Response {
		if err := ctx.Err(); err != nil {
			return rpccall.Fault(request, "cancelled", err.Error())
		}
		var value coreprotocol.Value
		var err error
		switch request.Method {
		case coreprotocol.ClientFilesCatalogExternal:
			var in coreprotocol.ClientCatalogRequest
			if err := rpccall.DecodeRequest(request, &in); err != nil {
				return rpccall.Fault(request, "invalid_request", err.Error())
			}
			path, pathErr := externalReadPath(in.Root)
			if pathErr != nil {
				return rpccall.Fault(request, "files_failed", pathErr.Error())
			}
			catalog, scanErr := pathbrowse.ScanPickerPaths(ctx, path, in.IncludeHidden)
			if scanErr != nil {
				return rpccall.Fault(request, "files_failed", scanErr.Error())
			}
			if _, err := externalReadPath(path); err != nil {
				return rpccall.Fault(request, "files_failed", err.Error())
			}
			value, err = wired(catalog, nil)
		case coreprotocol.ClientFilesReadExternal:
			var in coreprotocol.FileReadRequest
			if err := rpccall.DecodeRequest(request, &in); err != nil {
				return rpccall.Fault(request, "invalid_request", err.Error())
			}
			in.Path, err = externalReadPath(in.Path)
			if err == nil {
				value, err = wired(readFileChunk(ctx, filepath.VolumeName(in.Path)+string(filepath.Separator), in))
			}
		default:
			var in coreprotocol.FilePathRequest
			if err := rpccall.DecodeRequest(request, &in); err != nil {
				return rpccall.Fault(request, "invalid_request", err.Error())
			}
			if request.Method == coreprotocol.ClientFilesBrowse && watch.Scoped() {
				path, checkErr := workspaceFilePath(root, in.Path, false)
				if checkErr != nil {
					return rpccall.Fault(request, "files_failed", checkErr.Error())
				}
				if err := watch.Observe(ctx, request.Owner, path); err != nil {
					return rpccall.Fault(request, "files_failed", err.Error())
				}
			}
			external := request.Method == coreprotocol.ClientFilesBrowseExternal
			entries, readErr := browseClientDirectory(ctx, root, in.Path, external)
			if external {
				value, err = wired(coreprotocol.ExternalDirectory{Entries: entries, Drives: pathbrowse.Drives()}, readErr)
			} else {
				value, err = wiredList[coreprotocol.ClientDirectoryEntries](entries, readErr)
			}
		}
		if err != nil {
			return rpccall.Fault(request, "files_failed", err.Error())
		}
		return rpccall.RespondValue(request, value)
	}, true
}
