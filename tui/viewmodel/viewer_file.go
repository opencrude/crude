package viewmodel

import (
	"context"
	"crypto/sha256"
	"errors"
	"math"
	"os"

	"crude/core/coreprotocol"
	"crude/core/shellport"
	"crude/tui/pdfdoc"
)

// viewerFile owns a decoder's input until it has detached its pixels or
// geometry. Only a private completed copy can be mapped: truncating a live
// file mapped by a decoder can crash the process.
type viewerFile struct {
	data     []byte
	snapshot *paneImageSnapshot
	release  func()
}

func (v *viewerFile) close() {
	if v.release != nil {
		v.release()
	}
	if v.snapshot != nil {
		_ = os.Remove(v.snapshot.path)
	}
}

type viewerInput struct {
	check  func([]byte, int64) error
	mapAll bool
}

// readViewerFile uses the same range authority as the PDF reader. Unlike
// PDFium, these codecs need a contiguous slice. Stage large inputs on disk
// one verified range at a time rather than lifting the bulk RPC limit.
func readViewerFile(ctx context.Context, files shellport.ClientFiles, path string, external bool, opts viewerInput) (*viewerFile, error) {
	if ranges, ok := files.(shellport.LargeFiles); ok {
		return stageViewerFile(ctx, coreRangeReader(ranges, path, external), opts)
	}
	if files != nil {
		data, err := readPaneImage(ctx, files, path, external)
		if err != nil {
			return nil, err
		}
		return &viewerFile{data: data}, nil
	}
	read, closeFile, err := localRangeReader(path)
	if err != nil {
		return nil, err
	}
	defer closeFile()
	return stageViewerFile(ctx, read, opts)
}

// missingViewerFile returns an error only when the file does not exist. The
// viewer explains every other failure in its pane.
func missingViewerFile(ctx context.Context, files shellport.ClientFiles, path string, external bool) error {
	var err error
	if ranges, ok := files.(shellport.LargeFiles); ok {
		_, _, _, err = coreRangeReader(ranges, path, external)(ctx, 0, 1, "")
	} else if files == nil {
		_, err = os.Stat(path)
	}
	if errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func stageViewerFile(ctx context.Context, read pdfdoc.RangeReader, opts viewerInput) (*viewerFile, error) {
	const chunk = coreprotocol.MaxRangeRead
	first, total, version, err := read(ctx, 0, chunk, "")
	if err != nil {
		return nil, err
	}
	if version == "" || int64(len(first)) != min(total, chunk) {
		return nil, pdfdoc.ErrChanged
	}
	if opts.check != nil {
		if err := opts.check(first, total); err != nil {
			return nil, err
		}
	}
	if total > math.MaxInt {
		return nil, errors.New("file exceeds the address space of this device")
	}
	if total == int64(len(first)) && (!opts.mapAll || total == 0) {
		return &viewerFile{data: first}, nil
	}
	input := &viewerFile{}
	var f *os.File
	digest := sha256.New()
	if total > coreprotocol.MaxFileRead || opts.mapAll {
		f, err = os.CreateTemp("", "crude-pane-view-*")
		if err != nil {
			return nil, err
		}
		defer func() {
			if f != nil {
				_ = f.Close()
				_ = os.Remove(f.Name())
			}
		}()
	} else {
		input.data = make([]byte, total)
	}
	for off := int64(0); off < total; {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		data := first
		if off != 0 {
			var size int64
			var current string
			data, size, current, err = read(ctx, off, min(total-off, chunk), version)
			if err != nil {
				return nil, err
			}
			if version != current || size != total || int64(len(data)) != min(total-off, chunk) {
				return nil, pdfdoc.ErrChanged
			}
		}
		if f == nil {
			copy(input.data[off:], data)
		} else {
			if _, err := f.Write(data); err != nil {
				return nil, err
			}
			_, _ = digest.Write(data)
		}
		off += int64(len(data))
	}
	if f != nil {
		if err := f.Close(); err != nil {
			return nil, err
		}
		input.snapshot = &paneImageSnapshot{path: f.Name(), size: int(total)}
		copy(input.snapshot.digest[:], digest.Sum(nil))
		input.data, input.release, err = input.snapshot.open(ctx, true)
		if err != nil {
			return nil, err
		}
		f = nil // cleanup passes to the decoder or image store
	}
	return input, nil
}
