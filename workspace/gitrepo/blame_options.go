package gitrepo

import (
	"context"
	"os"
	"path/filepath"
	"strings"
)

// BlameOptions changes attribution only. Git reads blame.ignoreRevsFile by
// default; DisableIgnoreRevsFile resets the configured list for this read.
type BlameOptions struct{ IgnoreWhitespace, DetectMoves, DetectCopies, DisableIgnoreRevsFile bool }

func (o BlameOptions) blameFile(ctx context.Context, root, rel, content string) ([]BlameLine, error) {
	args := []string{"blame", "--line-porcelain"}
	if o.IgnoreWhitespace {
		args = append(args, "-w")
	}
	if o.DetectMoves {
		args = append(args, "-M")
	}
	if o.DetectCopies {
		args = append(args, "-C")
	}
	if o.DisableIgnoreRevsFile {
		args = append(args, "--ignore-revs-file=")
	}
	out, err := gitStdout(ctx, root, []byte(content), append(args, "--contents", "-", "--", rel)...)
	if err != nil && o.DisableIgnoreRevsFile && ctx.Err() == nil {
		out, err = blameWithoutList(ctx, root, []byte(content), append(args, "--contents", "-", "--", rel)...)
	}
	if err != nil {
		return nil, err
	}
	return parseBlamePorcelain(string(out))
}

// Git reads each configured file before processing --ignore-revs-file=.
// A missing file therefore defeats even the explicit reset. Isolate that
// retry in a temporary Git directory pointing at the real immutable objects.
// Never rename or edit a user's config to get a blame result.
func blameWithoutList(ctx context.Context, root string, content []byte, args ...string) ([]byte, error) {
	head, err := rewriteID(ctx, root, "HEAD")
	if err != nil {
		return nil, err
	}
	objects, err := gitNative(ctx, root, nil, nil, "rev-parse", "--path-format=absolute", "--git-path", "objects")
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("", "crude-blame-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	if err = os.Mkdir(filepath.Join(dir, "refs"), 0700); err != nil {
		return nil, err
	}
	if err = os.WriteFile(filepath.Join(dir, "HEAD"), []byte(head+"\n"), 0600); err != nil {
		return nil, err
	}
	env := []string{"GIT_DIR=" + dir, "GIT_WORK_TREE=" + root, "GIT_OBJECT_DIRECTORY=" + strings.TrimSuffix(string(objects), "\n"), "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_CONFIG_NOSYSTEM=1"}
	return gitNativeWithEnv(ctx, root, content, nil, env, args...)
}
