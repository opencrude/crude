package pdfdoc

import (
	"container/list"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
)

// Source is the bytes of a PDF file. ReadAt must be safe for concurrent
// use: every PDFium instance that has the document open reads through it.
type Source interface {
	io.ReaderAt
	Size() int64
}

// ErrChanged reports that the file changed after the document opened. Open
// it again to show the new version.
var ErrChanged error = &textError{"the file changed on disk", "The file changed on disk while it was being read."}

// sourceError lets a source say why its last read failed, so a call reports
// a changed file instead of a damaged one.
type sourceError interface{ Err() error }

// FileSource reads a local file.
type FileSource struct {
	f    *os.File
	size int64
}

// NewFileSource reads f, which is size bytes long. The caller keeps f open
// while documents use the source and closes it after.
func NewFileSource(f *os.File, size int64) *FileSource { return &FileSource{f: f, size: size} }

// ReadAt reads from the file.
func (s *FileSource) ReadAt(p []byte, off int64) (int, error) { return s.f.ReadAt(p, off) }

// Size returns the file's size when it was opened.
func (s *FileSource) Size() int64 { return s.size }

// RangeReader reads up to limit bytes at offset from a file of a version.
// An empty version reads the current file. It returns the bytes, the file's
// total size and version, or ErrChanged when the file is no longer version.
type RangeReader func(ctx context.Context, offset, limit int64, version string) (data []byte, total int64, current string, err error)

// Read sizes for a RangeSource.
const (
	// blockSize is the unit that a RangeSource reads and keeps.
	blockSize = 256 << 10
	// cacheBlocks bounds the blocks a RangeSource keeps: 48 MiB.
	cacheBlocks = 192
)

// RangeSource reads a file a block at a time through a RangeReader, as from
// a remote core, and keeps recent blocks. Every block comes from the version
// of the file that the first read saw, so a document never mixes versions.
type RangeSource struct {
	ctx     context.Context
	read    RangeReader
	size    int64
	version string

	mu      sync.Mutex
	blocks  map[int64]*list.Element
	order   *list.List // of *block, most recent first
	loading map[int64]*loadCall
	err     error
}

type block struct {
	index int64
	data  []byte
}

type loadCall struct {
	done chan struct{}
	data []byte
	err  error
}

// NewRangeSource reads the first block to learn the file's size and version.
// ctx bounds every read; cancel it when no document uses the source.
func NewRangeSource(ctx context.Context, read RangeReader) (*RangeSource, error) {
	data, total, version, err := read(ctx, 0, blockSize, "")
	if err != nil {
		return nil, err
	}
	if total < 0 || int64(len(data)) > total {
		return nil, fmt.Errorf("the file reported a wrong size")
	}
	s := &RangeSource{ctx: ctx, read: read, size: total, version: version,
		blocks: make(map[int64]*list.Element), order: list.New(), loading: make(map[int64]*loadCall)}
	s.store(0, data)
	return s, nil
}

// Size returns the file's size.
func (s *RangeSource) Size() int64 { return s.size }

// Version returns the version of the file that the source reads.
func (s *RangeSource) Version() string { return s.version }

// Err returns why the last read failed, or nil.
func (s *RangeSource) Err() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.err
}

// ReadAt reads from the cached blocks, loading the missing ones.
func (s *RangeSource) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, errors.New("negative offset")
	}
	n := 0
	for n < len(p) {
		at := off + int64(n)
		if at >= s.size {
			return n, io.EOF
		}
		index := at / blockSize
		data, err := s.block(index)
		if err != nil {
			return n, err
		}
		start := at - index*blockSize
		if start >= int64(len(data)) {
			return n, io.ErrUnexpectedEOF
		}
		n += copy(p[n:], data[start:])
	}
	return n, nil
}

func (s *RangeSource) block(index int64) ([]byte, error) {
	s.mu.Lock()
	if e, ok := s.blocks[index]; ok {
		s.order.MoveToFront(e)
		data := e.Value.(*block).data
		s.mu.Unlock()
		return data, nil
	}
	if call, ok := s.loading[index]; ok {
		s.mu.Unlock()
		<-call.done
		return call.data, call.err
	}
	call := &loadCall{done: make(chan struct{})}
	s.loading[index] = call
	s.mu.Unlock()

	offset := index * blockSize
	limit := min(int64(blockSize), s.size-offset)
	data, total, version, err := s.read(s.ctx, offset, limit, s.version)
	switch {
	case err != nil:
	case total != s.size || version != s.version:
		err = ErrChanged
	case int64(len(data)) != limit:
		err = io.ErrUnexpectedEOF
	}
	call.data, call.err = data, err
	s.mu.Lock()
	delete(s.loading, index)
	if err != nil {
		s.err = err
	} else {
		s.storeLocked(index, data)
	}
	s.mu.Unlock()
	close(call.done)
	return data, err
}

func (s *RangeSource) store(index int64, data []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.storeLocked(index, data)
}

func (s *RangeSource) storeLocked(index int64, data []byte) {
	if _, ok := s.blocks[index]; ok {
		return
	}
	s.blocks[index] = s.order.PushFront(&block{index: index, data: data})
	for s.order.Len() > cacheBlocks {
		last := s.order.Back()
		s.order.Remove(last)
		delete(s.blocks, last.Value.(*block).index)
	}
}

// textError is an error with the words Crude shows for it.
type textError struct{ err, text string }

func (e *textError) Error() string { return e.err }

// UserText says what went wrong in plain words.
func (e *textError) UserText() string { return e.text }
