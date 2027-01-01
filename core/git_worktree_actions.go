package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"crude/core/coreprotocol"
	"crude/core/internal/gitservice"
	"crude/core/internal/rpccall"
	"crude/internal/buildinfo"
	"crude/internal/network"
	"crude/types/usertext"
	"crude/workspace"
	"crude/workspace/commandrun"
	"crude/workspace/fileio"
	"crude/workspace/gitrepo"
)

const gitPatchFileLimit = 16 << 20

func gitWorktreeActionsServiceReply(request coreprotocol.Request, ws *workspace.Workspace, git *gitrepo.Service, canSelect bool) (func(context.Context) coreprotocol.Response, bool) {
	if !canSelect {
		return func(context.Context) coreprotocol.Response {
			return rpccall.FaultOf(request, "ownership_blocked", usertext.InputError("Use the Git repositories menu for worktree and patch actions."))
		}, true
	}
	root, store, documents := ws.RootPath, ws.LocalHistory, ws.LiveDocuments
	resolve := func(ctx context.Context, selected string) (*gitrepo.Service, error) {
		if selected == "" {
			return nil, errors.New("select a Git repository first")
		}
		return gitservice.ResolveRepository(ctx, git, selected, true)
	}
	switch request.Method {
	case coreprotocol.GitListWorktrees:
		return gitservice.Bind(request, func(ctx context.Context, in coreprotocol.GitListWorktreesRequest) (coreprotocol.GitListWorktreesResult, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.GitListWorktreesResult{}, err
			}
			worktrees, err := service.ListWorktrees(ctx)
			return coreprotocol.GitListWorktreesResult{Worktrees: worktrees}, err
		})
	case coreprotocol.GitPreviewWorktree:
		return gitservice.Bind(request, func(ctx context.Context, in coreprotocol.GitPreviewWorktreeRequest) (coreprotocol.GitPreviewWorktreeResult, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.GitPreviewWorktreeResult{}, err
			}
			path, err := gitWorktreePath(root, in.Path)
			if err != nil {
				return coreprotocol.GitPreviewWorktreeResult{}, err
			}
			preview, err := service.PreviewWorktreeInclude(ctx, in.Branch, path, gitrepo.WorktreeIncludeLimits{}, in.Setup)
			return coreprotocol.GitPreviewWorktreeResult{Preview: preview}, err
		})
	case coreprotocol.GitCreateWorktree:
		return gitservice.Bind(request, func(ctx context.Context, in coreprotocol.GitCreateWorktreeRequest) (coreprotocol.GitCreateWorktreeResult, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.GitCreateWorktreeResult{}, err
			}
			if len(in.Setup) > 0 && (in.Token == "" || !ws.EffectiveAnalysisSettings().Trusted()) {
				return coreprotocol.GitCreateWorktreeResult{}, errors.New("trust this workspace and review the setup command first")
			}
			// Reviewed creation acquires the mutation lock in the service, then
			// checks the parent identity and source bytes before creating anything.
			if in.Token == "" {
				if strings.HasPrefix(in.Path, "../") {
					return coreprotocol.GitCreateWorktreeResult{}, errors.New("review the worktree before creating a folder beside it")
				}
				unlock, err := fileio.LockMutationContext(ctx)
				if err != nil {
					return coreprotocol.GitCreateWorktreeResult{}, err
				}
				defer unlock()
			}
			path, err := gitWorktreePath(root, in.Path)
			if err != nil {
				return coreprotocol.GitCreateWorktreeResult{}, err
			}
			if in.Token != "" {
				preview, err := service.PreviewWorktreeInclude(ctx, in.Branch, path, gitrepo.WorktreeIncludeLimits{}, in.Setup)
				if err == nil && preview.Token != in.Token {
					err = gitrepo.ErrIncludeStale
				}
				if err != nil {
					return coreprotocol.GitCreateWorktreeResult{}, err
				}
				worktree, err := service.CreateWorktreeWithIncludes(ctx, preview)
				if err == nil && len(in.Setup) > 0 {
					if !ws.EffectiveAnalysisSettings().Trusted() {
						return coreprotocol.GitCreateWorktreeResult{Worktree: worktree, SetupProblem: coreprotocol.NewFault("", usertext.InputError("The worktree was created. Setup did not run because workspace trust changed."))}, nil
					}
					if err = runWorktreeSetup(ctx, worktree.Path, preview.Setup); err != nil {
						return coreprotocol.GitCreateWorktreeResult{Worktree: worktree, SetupProblem: coreprotocol.NewFault("", usertext.Explain("The worktree was created, but setup failed. Open its terminal to check it.", err))}, nil
					}
				}
				return coreprotocol.GitCreateWorktreeResult{Worktree: worktree}, err
			}
			worktree, err := service.CreateWorktree(ctx, in.Branch, path)
			return coreprotocol.GitCreateWorktreeResult{Worktree: worktree}, err
		})
	case coreprotocol.GitExportPatch:
		return gitservice.Bind(request, func(ctx context.Context, in coreprotocol.GitExportPatchRequest) (coreprotocol.Empty, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.Empty{}, err
			}
			return coreprotocol.Empty{}, exportGitPatchFile(ctx, service, root, in.Path, func() ([]byte, error) {
				if in.Commit != "" {
					return service.CommitPatch(ctx, in.Commit)
				}
				if len(in.Changes) > 0 {
					return service.SelectedPatch(ctx, in.Changes)
				}
				return service.ExportPatch(ctx, in.Area)
			})
		})
	case coreprotocol.GitCheckPatch:
		return gitservice.Bind(request, func(ctx context.Context, in coreprotocol.GitCheckPatchRequest) (coreprotocol.GitCheckPatchResult, error) {
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.GitCheckPatchResult{}, err
			}
			data, digest, err := readGitPatchSource(ctx, service, root, in.Path, in.Text)
			var paths []string
			if err == nil {
				paths, err = service.CheckPatchPaths(ctx, data)
			}
			if err != nil {
				return coreprotocol.GitCheckPatchResult{}, err
			}
			return coreprotocol.GitCheckPatchResult{Digest: digest, Paths: paths}, nil
		})
	case coreprotocol.GitApplyPatch:
		return gitservice.Bind(request, func(ctx context.Context, in coreprotocol.GitApplyPatchRequest) (coreprotocol.GitApplyPatchResult, error) {
			if store == nil || documents == nil {
				return coreprotocol.GitApplyPatchResult{}, errors.New("applying a patch needs Local History. Check Workspace settings and try again")
			}
			service, err := resolve(ctx, in.RepositoryRoot)
			if err != nil {
				return coreprotocol.GitApplyPatchResult{}, err
			}
			data, digest, err := readGitPatchSource(ctx, service, root, in.Path, in.Text)
			if err != nil {
				return coreprotocol.GitApplyPatchResult{}, err
			}
			if in.Digest != digest {
				return coreprotocol.GitApplyPatchResult{}, errors.New("the patch changed or was not checked. Check it again before applying it")
			}
			safetyID, err := gitrepo.ApplyPatch(ctx, service, store, documents.HistoryMutationGuard(), data)
			return coreprotocol.GitApplyPatchResult{SafetyID: safetyID}, err
		})
	default:
		return nil, false
	}
}

// gitWorktreePath accepts a new folder in the workspace, or one beside it: a
// worktree inside its own repository would show there as new files.
func gitWorktreePath(root, name string) (string, error) {
	beside, ok := strings.CutPrefix(name, "../")
	if !ok {
		return gitWorkspacePath(root, name, true)
	}
	if beside == "" || strings.ContainsAny(beside, `/\:`) {
		return "", errors.New("enter a folder in the workspace, or ../name for one beside it")
	}
	return gitWorkspacePath(filepath.Dir(root), beside, true)
}

// gitWorkspacePath accepts canonical slash paths independently of the shell OS.
// The core's existing file owner rejects symlink components on the host.
func gitWorkspacePath(root, name string, create bool) (string, error) {
	path := filepath.FromSlash(name)
	if name == "" || path == "." || !filepath.IsLocal(path) || path != filepath.Clean(path) ||
		strings.ContainsAny(name, `\:`) || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return "", errors.New("enter a path relative to the workspace")
	}
	for part := range strings.SplitSeq(name, "/") {
		if strings.EqualFold(part, ".git") || strings.EqualFold(part, buildinfo.DataDir()) {
			return "", errors.New("choose a path outside Git and Crude data folders")
		}
	}
	absolute, err := workspaceFilePath(root, path, create)
	if err != nil {
		return "", err
	}
	if create {
		parent, err := os.Stat(filepath.Dir(absolute))
		if err != nil || !parent.IsDir() {
			return "", errors.New("choose a path in an existing folder")
		}
		if _, err := os.Lstat(absolute); !errors.Is(err, os.ErrNotExist) {
			return "", errors.New("choose a path that does not exist")
		}
	}
	return absolute, nil
}

func readGitPatchSource(ctx context.Context, service *gitrepo.Service, root, path, text string) ([]byte, string, error) {
	if text == "" {
		return readGitPatchFile(ctx, service, root, path)
	}
	if path != "" || len(text) > gitPatchFileLimit {
		return nil, "", errors.New("supply one patch of at most 16 MiB")
	}
	data := []byte(text)
	digest := sha256.Sum256(data)
	return data, hex.EncodeToString(digest[:]), nil
}

func readGitPatchFile(ctx context.Context, service *gitrepo.Service, root, name string) ([]byte, string, error) {
	path, err := gitWorkspacePath(root, name, false)
	if err != nil {
		return nil, "", err
	}
	if err := service.CheckPatchFilePath(ctx, path); err != nil {
		return nil, "", err
	}
	fsRoot, err := os.OpenRoot(root)
	if err != nil {
		return nil, "", err
	}
	defer fsRoot.Close()
	file, err := fileio.OpenRootRegular(ctx, fsRoot, filepath.FromSlash(name))
	if err != nil {
		return nil, "", err
	}
	defer file.Close()
	before, err := file.Stat()
	if err != nil {
		return nil, "", err
	}
	if before.Size() == 0 || before.Size() > gitPatchFileLimit {
		return nil, "", errors.New("select a nonempty patch of at most 16 MiB")
	}
	data, err := io.ReadAll(io.LimitReader(file, gitPatchFileLimit+1))
	if err != nil {
		return nil, "", err
	}
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}
	if _, err := gitWorkspacePath(root, name, false); err != nil {
		return nil, "", err
	}
	current, err := os.Lstat(path)
	if err != nil || len(data) > gitPatchFileLimit || int64(len(data)) != before.Size() || !os.SameFile(before, current) ||
		!current.ModTime().Equal(before.ModTime()) || current.Size() != before.Size() || current.Mode() != before.Mode() {
		return nil, "", errors.New("the patch changed during the check. Check it again")
	}
	digest := sha256.Sum256(data)
	return data, hex.EncodeToString(digest[:]), nil
}

func exportGitPatchFile(ctx context.Context, service *gitrepo.Service, root, name string, read func() ([]byte, error)) error {
	path, err := gitWorkspacePath(root, name, true)
	if err != nil {
		return err
	}
	if err := service.CheckPatchFilePath(ctx, path); err != nil {
		return err
	}
	data, err := read()
	if err != nil {
		return err
	}
	if len(data) == 0 {
		return errors.New("there are no tracked changes in this area")
	}
	if len(data) > gitPatchFileLimit {
		return errors.New("the patch exceeds 16 MiB. Export fewer changes")
	}
	unlock, err := fileio.LockMutationContext(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	check := func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, err := gitWorkspacePath(root, name, true); err != nil {
			return err
		}
		return service.CheckPatchFilePath(ctx, path)
	}
	if err := check(); err != nil {
		return err
	}
	if err := fileio.WriteAtomicNewChecked(path, data, 0600, check); err != nil {
		if fileio.WriteCommitted(err) {
			return fmt.Errorf("the patch file exists, but saving it could not be confirmed. Check the file before trying again: %w", err)
		}
		return err
	}
	return nil
}

// runWorktreeSetup runs the program the person reviewed, without shell expansion.
func runWorktreeSetup(ctx context.Context, dir string, args []string) error {
	if len(args) == 0 || args[0] == "" {
		return errors.New("enter a setup program")
	}
	program, err := commandrun.ResolveProgram(dir, args[0])
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	_, err = commandrun.RunOwnedCommand(ctx, commandrun.OwnedCommand{Executable: program, Directory: dir, Arguments: args[1:], Environment: network.RouteOf(ctx).Environ(), OutputLimit: 4096})
	return err
}
