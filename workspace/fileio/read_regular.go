package fileio

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math"
	"os"
)

// ErrNotRegular means the input is a link, directory or special file.
var ErrNotRegular = errors.New("fileio: input is not a regular non-link file")

// ErrReadLimit means a regular input exceeds the caller's byte bound.
var ErrReadLimit = errors.New("fileio: regular input exceeds read bound")

// ReadRegularNoFollow reads at most maxBytes from a regular file. The native
// opener never follows the final path component and never waits for a FIFO
// writer, including when that component is replaced after Lstat. It verifies
// the opened identity before reading. Parent-directory traversal is the caller's
// responsibility; this is not a filesystem sandbox.
//
// Cancellation is checked before admission and between bounded reads. Like
// ordinary directory traversal, a kernel call on a stalled filesystem cannot
// be preempted by context cancellation.
func ReadRegularNoFollow(ctx context.Context, path string, maxBytes int64) ([]byte, error) {
	f, size, err := openRegularBounded(ctx, path, maxBytes)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	// The handle already gave us a size. Avoid geometrically growing and
	// copying a second large evidence image; keep the read limit in force
	// if the file changes. ReadFrom needs MinRead spare for its EOF probe.
	var data bytes.Buffer
	if size > 0 && size <= math.MaxInt-bytes.MinRead {
		data.Grow(int(size) + bytes.MinRead)
	}
	if _, err := data.ReadFrom(io.LimitReader(regularContextReader{ctx, f}, maxBytes+1)); err != nil {
		return nil, err
	}
	if int64(data.Len()) > maxBytes {
		return nil, ErrReadLimit
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return data.Bytes(), nil
}

// CopyRegularNoFollow streams a regular file into w with the checks of
// ReadRegularNoFollow, without holding the file in memory. It returns the
// bytes copied. A caller that hashes large evidence uses it.
func CopyRegularNoFollow(ctx context.Context, w io.Writer, path string, maxBytes int64) (int64, error) {
	f, _, err := openRegularBounded(ctx, path, maxBytes)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	n, err := io.Copy(w, io.LimitReader(regularContextReader{ctx, f}, maxBytes+1))
	if err != nil {
		return n, err
	}
	if n > maxBytes {
		return n, ErrReadLimit
	}
	return n, ctx.Err()
}

// openRegularBounded opens a regular file without following its final
// component and checks that the opened file is the one that was examined and
// is within maxBytes. It returns the opened size.
func openRegularBounded(ctx context.Context, path string, maxBytes int64) (*os.File, int64, error) {
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}
	if maxBytes < 0 || maxBytes == int64(^uint64(0)>>1) {
		return nil, 0, ErrReadLimit
	}
	before, err := os.Lstat(path)
	if err != nil {
		return nil, 0, err
	}
	if !before.Mode().IsRegular() {
		return nil, 0, ErrNotRegular
	}
	if before.Size() > maxBytes {
		return nil, 0, ErrReadLimit
	}
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}
	f, err := openRegularNoFollow(path)
	if err != nil {
		return nil, 0, err
	}
	opened, err := f.Stat()
	if err == nil && !opened.Mode().IsRegular() {
		err = ErrNotRegular
	}
	if err == nil && !os.SameFile(before, opened) {
		err = errors.New("fileio: regular input changed while opening")
	}
	if err == nil && opened.Size() > maxBytes {
		err = ErrReadLimit
	}
	if err != nil {
		f.Close()
		return nil, 0, err
	}
	return f, opened.Size(), nil
}

type regularContextReader struct {
	ctx  context.Context
	file *os.File
}

func (r regularContextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.file.Read(p[:min(len(p), 32<<10)])
}
