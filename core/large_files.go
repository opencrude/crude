package core

import (
	"context"
	"crude/types/usertext"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"

	"crude/core/coreprotocol"
	"crude/internal/buildinfo"
	"crude/text/fileindex"
	"crude/workspace/fileio"
)

func fileChanged() error {
	return coreprotocol.NewFault(coreprotocol.FaultFileChanged, usertext.InputError("The file changed on disk after Crude read it. Open it again to see the change."))
}

// largeFilePath checks a path for a ranged read or a spliced write: inside
// the workspace, or anywhere on the host when external, with no links.
func largeFilePath(root, path string, external bool) (string, string, error) {
	if external {
		path, err := externalReadPath(path)
		if err != nil {
			return "", "", err
		}
		return filepath.VolumeName(path) + string(filepath.Separator), path, nil
	}
	path, err := workspaceFilePath(root, path, false)
	return root, path, err
}

// readFileRange reads one part of a file of any size.
func readFileRange(ctx context.Context, root string, in coreprotocol.FileRangeRequest) (coreprotocol.FileRange, error) {
	var out coreprotocol.FileRange
	if in.Offset < 0 || in.Limit < 0 || in.Limit > coreprotocol.MaxRangeRead {
		return out, fmt.Errorf("a ranged read takes a nonnegative offset and at most %d bytes", coreprotocol.MaxRangeRead)
	}
	base, path, err := largeFilePath(root, in.Path, in.External)
	if err != nil {
		return out, err
	}
	f, err := openCheckedFile(base, path, math.MaxInt64)
	if err != nil {
		return out, err
	}
	defer func() { _ = f.Close() }()
	version := in.Version
	if version != "" {
		if !fileio.FileVersionMatches(path, f.before, version) {
			return out, fileChanged()
		}
	} else if version, err = fileio.FileChangeVersion(path, f.before); err != nil {
		return out, fileChanged()
	}
	size := f.before.Size()
	offset := min(in.Offset, size)
	var data []byte
	var index *fileindex.Batch
	if in.Search != nil {
		if in.Index != nil || in.Limit != 0 || in.Version == "" {
			return out, errors.New("a search requires a pinned file version")
		}
		out.Match, err = fileindex.Find(ctx, f, in.Offset, size, *in.Search)
		if err != nil {
			return out, err
		}
	} else if in.Index != nil {
		if in.Limit != 0 || in.Version == "" {
			return out, errors.New("an index requires a file version and no byte range")
		}
		index, err = fileindex.Scan(ctx, f, in.Offset, size, *in.Index)
		if err != nil {
			return out, err
		}
	} else {
		data = make([]byte, min(int64(in.Limit), size-offset))
		if _, err = f.ReadAt(data, offset); err != nil {
			return out, err
		}
	}
	if err = ctx.Err(); err != nil {
		return out, err
	}
	if !fileio.FileVersionMatches(path, f.before, version) || f.verify() != nil {
		return out, fileChanged()
	}
	return coreprotocol.FileRange{Match: out.Match, Index: index, Path: f.path, Offset: offset, Data: data, Total: size, Version: version}, nil
}

// spliceFile writes a new file from the pieces: text from the request and
// ranges copied from the file on disk. It replaces the file atomically, and
// only while the file still has the version that the shell read.
func spliceFile(ctx context.Context, root string, in coreprotocol.FileSpliceRequest) (coreprotocol.FileSpliceResult, error) {
	var out coreprotocol.FileSpliceResult
	if len(in.Pieces) > coreprotocol.MaxSplicePieces {
		return out, errors.New("the save has too many separate changes")
	}
	base, path, err := largeFilePath(root, in.Path, in.External)
	if err != nil {
		return out, err
	}
	unlock := fileio.LockFileMutation(path)
	defer unlock()
	f, err := openCheckedFile(base, path, math.MaxInt64)
	if err != nil {
		return out, err
	}
	defer func() { _ = f.Close() }()
	if !fileio.FileVersionMatches(path, f.before, in.Version) {
		return out, fileChanged()
	}
	size, data := f.before.Size(), 0
	var lastEnd int64
	for _, p := range in.Pieces {
		switch {
		case len(p.Data) > 0 && p.Length == 0 && p.Offset == 0:
			data += len(p.Data)
		case len(p.Data) == 0 && p.Length > 0 && p.Offset >= lastEnd && p.Offset <= size-p.Length:
			lastEnd = p.Offset + p.Length
		default:
			return out, errors.New("a piece of the save is outside the file")
		}
	}
	if data > coreprotocol.MaxSpliceData {
		return out, fmt.Errorf("the new text in one save is limited to %d MiB", coreprotocol.MaxSpliceData>>20)
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), buildinfo.DataDirName+"_tmp_*")
	if err != nil {
		return out, err
	}
	stage := tmp.Name()
	published := false
	defer func() {
		if !published {
			_ = tmp.Close()
			_ = os.Remove(stage)
		}
	}()
	if err = tmp.Chmod(f.before.Mode().Perm()); err != nil {
		return out, err
	}
	buf := make([]byte, 4<<20)
	for _, p := range in.Pieces {
		if err = ctx.Err(); err != nil {
			return out, err
		}
		if len(p.Data) > 0 {
			if _, err = tmp.Write(p.Data); err != nil {
				return out, err
			}
			continue
		}
		section := io.NewSectionReader(f, p.Offset, p.Length)
		for {
			if err = ctx.Err(); err != nil {
				return out, err
			}
			n, readErr := section.Read(buf)
			if n > 0 {
				if _, err = tmp.Write(buf[:n]); err != nil {
					return out, err
				}
			}
			if errors.Is(readErr, io.EOF) {
				break
			}
			if readErr != nil {
				return out, readErr
			}
		}
	}
	if err = tmp.Sync(); err != nil {
		return out, err
	}
	if err = tmp.Close(); err != nil {
		return out, err
	}
	recheck := func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !fileio.FileVersionMatches(path, f.before, in.Version) || f.verify() != nil {
			return fileChanged()
		}
		return nil
	}
	if err = fileio.CommitAtomicFileChecked(stage, path, recheck); err != nil && !fileio.WriteCommitted(err) {
		if checkErr := recheck(); checkErr != nil {
			return out, checkErr
		}
		return out, err
	}
	published = true
	after, statErr := os.Lstat(path)
	if statErr != nil {
		return out, statErr
	}
	version, err := fileio.FileChangeVersion(path, after)
	if err != nil {
		return out, err
	}
	return coreprotocol.FileSpliceResult{Path: path, Total: after.Size(), Version: version}, nil
}
