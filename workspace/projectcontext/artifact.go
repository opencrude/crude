package projectcontext

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"crude/workspace/fileio"
)

// This cooperative read confines resolution to one opened root and rejects
// observed symlinks, nonregular files, replacement and metadata changes. It is
// not a hostile-same-user filesystem sandbox or a hard kernel-I/O deadline.
type projectArtifactStamp struct {
	info    os.FileInfo
	parents []os.FileInfo
}

func readProjectArtifact(ctx context.Context, root, path string, budget int64) (_ []byte, _ projectArtifactStamp, resultErr error) {
	if !validProjectArtifactPath(path) || budget < 0 || budget > projectContextMaxBytes {
		return nil, projectArtifactStamp{}, ErrSelection
	}
	if err := ctx.Err(); err != nil {
		return nil, projectArtifactStamp{}, err
	}
	dir, err := os.OpenRoot(root)
	if err != nil {
		return nil, projectArtifactStamp{}, err
	}
	defer func() { resultErr = errors.Join(resultErr, dir.Close()) }()
	parents, err := projectArtifactParents(dir, path)
	if err != nil {
		return nil, projectArtifactStamp{}, err
	}
	before, err := dir.Lstat(path)
	if err != nil {
		return nil, projectArtifactStamp{}, err
	}
	if !before.Mode().IsRegular() || before.Size() > budget {
		return nil, projectArtifactStamp{}, ErrSelection
	}
	file, err := fileio.OpenRootRegular(ctx, dir, path)
	if errors.Is(err, fileio.ErrNotRegular) {
		return nil, projectArtifactStamp{}, ErrChanged
	}
	if err != nil {
		return nil, projectArtifactStamp{}, err
	}
	defer func() { resultErr = errors.Join(resultErr, file.Close()) }()
	opened, err := file.Stat()
	if err != nil || !fileio.SameFileStamp(before, opened) {
		return nil, projectArtifactStamp{}, ErrChanged
	}
	content, err := io.ReadAll(io.LimitReader(projectContextReader{ctx, file}, budget+1))
	if err != nil {
		return nil, projectArtifactStamp{}, err
	}
	after, err := file.Stat()
	if err != nil || !fileio.SameFileStamp(opened, after) {
		return nil, projectArtifactStamp{}, ErrChanged
	}
	current, err := dir.Lstat(path)
	if err != nil || !fileio.SameFileStamp(after, current) || int64(len(content)) > budget {
		return nil, projectArtifactStamp{}, ErrChanged
	}
	again, err := projectArtifactParents(dir, path)
	if err != nil || len(again) != len(parents) {
		return nil, projectArtifactStamp{}, ErrChanged
	}
	for i, parent := range parents {
		if !os.SameFile(parent, again[i]) {
			return nil, projectArtifactStamp{}, ErrChanged
		}
	}
	return content, projectArtifactStamp{after, parents}, ctx.Err()
}

func validateProjectArtifact(ctx context.Context, root, path string, stamp projectArtifactStamp) (resultErr error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	dir, err := os.OpenRoot(root)
	if err != nil {
		return err
	}
	defer func() { resultErr = errors.Join(resultErr, dir.Close()) }()
	info, err := dir.Lstat(path)
	if err != nil || !fileio.SameFileStamp(stamp.info, info) {
		return ErrChanged
	}
	parents, err := projectArtifactParents(dir, path)
	if err != nil || len(parents) != len(stamp.parents) {
		return ErrChanged
	}
	for i, parent := range parents {
		if !os.SameFile(parent, stamp.parents[i]) {
			return ErrChanged
		}
	}
	return ctx.Err()
}

func projectArtifactParents(root *os.Root, path string) ([]os.FileInfo, error) {
	var parents []os.FileInfo
	current := "."
	for _, component := range strings.Split(filepath.Dir(path), string(filepath.Separator)) {
		current = filepath.Join(current, component)
		info, err := root.Lstat(current)
		if err != nil {
			return nil, err
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return nil, ErrSelection
		}
		parents = append(parents, info)
	}
	return parents, nil
}

type projectContextReader struct {
	ctx context.Context
	r   io.Reader
}

func (r projectContextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}
