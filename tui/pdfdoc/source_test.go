package pdfdoc

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"crude/internal/testpdf"
)

type fakeFile struct {
	mu      sync.Mutex
	data    []byte
	version string
	reads   atomic.Int64
}

func (f *fakeFile) read(_ context.Context, offset, limit int64, version string) ([]byte, int64, string, error) {
	f.reads.Add(1)
	f.mu.Lock()
	defer f.mu.Unlock()
	if version != "" && version != f.version {
		return nil, int64(len(f.data)), f.version, ErrChanged
	}
	end := min(offset+limit, int64(len(f.data)))
	return bytes.Clone(f.data[offset:end]), int64(len(f.data)), f.version, nil
}

func TestRangeSourceReadsAndCaches(t *testing.T) {
	data := bytes.Repeat([]byte("0123456789"), blockSize/2)
	file := &fakeFile{data: data, version: "v1"}
	src, err := NewRangeSource(context.Background(), file.read)
	if err != nil {
		t.Fatal(err)
	}
	if src.Size() != int64(len(data)) || src.Version() != "v1" {
		t.Fatalf("size %d version %q", src.Size(), src.Version())
	}
	got, err := io.ReadAll(io.NewSectionReader(src, 0, src.Size()))
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("read all: %v", err)
	}
	reads := file.reads.Load()
	p := make([]byte, 100)
	if _, err := src.ReadAt(p, blockSize-50); err != nil || !bytes.Equal(p, data[blockSize-50:blockSize+50]) {
		t.Fatalf("read across blocks: %v", err)
	}
	if file.reads.Load() != reads {
		t.Errorf("cached blocks read again")
	}
	if n, err := src.ReadAt(p, src.Size()-10); n != 10 || err != io.EOF {
		t.Errorf("read at end = %d, %v", n, err)
	}
}

func TestRangeSourceNoticesChange(t *testing.T) {
	file := &fakeFile{data: make([]byte, blockSize*3), version: "v1"}
	src, err := NewRangeSource(context.Background(), file.read)
	if err != nil {
		t.Fatal(err)
	}
	file.mu.Lock()
	file.version = "v2"
	file.mu.Unlock()
	if _, err := src.ReadAt(make([]byte, 10), blockSize*2); !errors.Is(err, ErrChanged) {
		t.Fatalf("err = %v", err)
	}
	if !errors.Is(src.Err(), ErrChanged) {
		t.Fatalf("Err() = %v", src.Err())
	}
}

func TestOpenOverRangeSourceAndFile(t *testing.T) {
	data := testpdf.Book(200).Bytes()
	file := &fakeFile{data: data, version: "v1"}
	src, err := NewRangeSource(context.Background(), file.read)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := Open(context.Background(), src, "")
	if err != nil {
		t.Fatal(err)
	}
	defer doc.Close()
	if n := len(doc.Info().Pages); n != 200 {
		t.Fatalf("pages = %d", n)
	}
	text, err := doc.Plain(context.Background(), 150)
	if err != nil || !strings.Contains(text, "page 151") {
		t.Fatalf("text = %.60q %v", text, err)
	}
	// The file changes: reads that were not cached fail with ErrChanged.
	file.mu.Lock()
	file.version = "v2"
	file.mu.Unlock()
	src.mu.Lock()
	for k, e := range src.blocks {
		src.order.Remove(e)
		delete(src.blocks, k)
	}
	src.mu.Unlock()
	if _, err := doc.Plain(context.Background(), 3); !errors.Is(err, ErrChanged) {
		t.Fatalf("after change: %v", err)
	}

	path := filepath.Join(t.TempDir(), "book.pdf")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	local, err := Open(context.Background(), io.NewSectionReader(f, 0, int64(len(data))), "")
	if err != nil {
		t.Fatal(err)
	}
	defer local.Close()
	if n := len(local.Info().Outline); n != 20 {
		t.Fatalf("outline = %d", n)
	}
}

// A large zero-filled whitespace gap before xref is legal PDF. Supply that
// gap virtually so the test fails if the engine attempts a sequential read.
func TestMultiGiBPDFReadsOnlyDemandedBlocks(t *testing.T) {
	data := testpdf.Book(2200).Bytes()
	at := bytes.LastIndex(data, []byte("\nxref\n")) + 1
	if at <= 0 {
		t.Fatal("missing xref")
	}
	const gap = int64(3) << 30
	trailer := bytes.Replace(data[at:], []byte(fmt.Sprintf("startxref\n%d", at)), []byte(fmt.Sprintf("startxref\n%d", gap+int64(at))), 1)
	var fetched atomic.Int64
	src, err := NewRangeSource(t.Context(), func(_ context.Context, off, limit int64, _ string) ([]byte, int64, string, error) {
		size := int64(at) + gap + int64(len(trailer))
		n := min(size-off, limit)
		if fetched.Add(n) > 24<<20 {
			return nil, 0, "", errors.New("read unrelated PDF data")
		}
		b := make([]byte, n)
		if off < int64(at) {
			copy(b, data[off:at])
		}
		if x := int64(at) + gap; off+n > x {
			copy(b[max(0, x-off):], trailer[max(0, off-x):])
		}
		return b, size, "large", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	doc, err := OpenPreview(t.Context(), src, "")
	if err != nil {
		t.Fatal(err)
	}
	defer doc.Close()
	for _, page := range []int{0, 2199, 1023, 7} {
		text, err := doc.Plain(t.Context(), page)
		if err != nil || !strings.Contains(text, fmt.Sprintf("page %d:", page+1)) {
			t.Fatalf("page %d: %.44q %v", page, text, err)
		}
	}
	t.Logf("%d bytes requested for %d byte document", fetched.Load(), src.Size())
}
