package core

import (
	"context"
	"errors"
	"path/filepath"

	"crude/core/coreprotocol"
	"crude/core/internal/rpccall"
	"crude/text/textencoding"
	"crude/types/usertext"
	"crude/workspace/fileio"
)

func (a *actor) prepareProjectReplace(request coreprotocol.Request) (func(context.Context) coreprotocol.Response, bool) {
	if request.Method != coreprotocol.ProjectReplacePlan {
		return nil, false
	}
	var input coreprotocol.ProjectReplaceRequest
	if err := rpccall.DecodeRequest(request, &input); err != nil {
		return func(context.Context) coreprotocol.Response {
			return rpccall.FaultOf(request, "invalid_request", err)
		}, true
	}
	root, docs := a.ws.RootPath, a.ws.LiveDocuments
	return func(ctx context.Context) coreprotocol.Response {
		if len(input.Search.Hits) > 10000 || len(input.Replacement) > 1<<20 {
			return rpccall.Fault(request, "invalid_request", "replacement plan exceeds bounded inputs")
		}
		matches, err := input.Search.Matches()
		if err != nil {
			return rpccall.FaultOf(request, "invalid_request", err)
		}
		for i := range matches {
			p, err := workspaceFilePath(root, matches[i].Path, false)
			if err != nil {
				return rpccall.FaultOf(request, "files_failed", err)
			}
			// Do not trust a display name to establish scope. Use the same
			// validated host path for mask checks and the content read.
			rel, err := filepath.Rel(root, p)
			if err != nil {
				return rpccall.FaultOf(request, "files_failed", err)
			}
			rel = filepath.ToSlash(rel)
			if label := matches[i].RelativePath; label != "" && filepath.ToSlash(label) != rel {
				return rpccall.FaultOf(request, "files_failed", usertext.InputError("A file path changed. Find the files again."))
			}
			matches[i].RelativePath = rel
			matches[i].Path = p
		}
		edits, skipped, err := fileio.PlanProjectReplaceWithin(matches, input.Query, input.Replacement, input.Options, func(path string) ([]byte, error) {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if docs != nil {
				if s, ok := docs.SnapshotIfOpen(path); ok {
					return textencoding.EncodeText(s.Text, s.Encoding)
				}
			}
			chunk, err := readFileChunk(ctx, root, coreprotocol.FileReadRequest{Path: path, Limit: coreprotocol.MaxFileChunk})
			if err != nil {
				return nil, err
			}
			if chunk.Total > 16<<20 {
				return nil, errors.New("replacement document exceeds 16 MiB")
			}
			return chunk.Data, nil
		}, rpccall.MaxResultBytes)
		if err != nil {
			return rpccall.FaultOf(request, "files_failed", err)
		}
		return rpccall.Respond(request, coreprotocol.ProjectReplaceResult{Edits: edits, Skipped: skipped})
	}, true
}
