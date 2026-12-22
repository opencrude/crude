package core

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"crude/core/coreprotocol"
	"crude/text/fileindex"
)

func TestLargeFileSameSizeRewrite(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "notes.md")
	if err := os.WriteFile(path, []byte("first"), 0600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	req := coreprotocol.FileRangeRequest{Path: path, Limit: 5}
	first, err := readFileRange(t.Context(), root, req)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("other"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	req.Version = first.Version
	if _, err := readFileRange(t.Context(), root, req); err == nil {
		t.Error("mixed pages from two revisions")
	}
	_, err = spliceFile(t.Context(), root, coreprotocol.FileSpliceRequest{Path: path, Version: first.Version,
		Pieces: []coreprotocol.FileSplicePiece{{Data: []byte("local")}}})
	if data, readErr := os.ReadFile(path); err == nil || readErr != nil || string(data) != "other" {
		t.Fatalf("stale save overwrote another writer: %q, %v, %v", data, err, readErr)
	}
}

// A ranged read returns one part of a file and its version; a spliced save
// copies the unchanged parts from disk and writes only the new text. A save
// over a file that changed on disk is refused and leaves the file as it is.
func TestLargeFileRangeAndSplice(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "big.md")
	text := strings.Repeat("0123456789", 1000)
	if err := os.WriteFile(path, []byte(text), 0o640); err != nil {
		t.Fatal(err)
	}
	// Windows has no Unix permission bits, so compare with what the
	// system reports for the file before the save.
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	got, err := readFileRange(t.Context(), root, coreprotocol.FileRangeRequest{Path: path, Offset: 9995, Limit: 100})
	if err != nil || string(got.Data) != "56789" || got.Total != 10000 || got.Version == "" {
		t.Fatalf("range=%q total=%d version=%q err=%v", got.Data, got.Total, got.Version, err)
	}
	if _, err := readFileRange(t.Context(), root, coreprotocol.FileRangeRequest{Path: path, Limit: coreprotocol.MaxRangeRead + 1}); err == nil {
		t.Fatal("an oversized range was read")
	}
	pieces := []coreprotocol.FileSplicePiece{
		{Offset: 0, Length: 10},
		{Data: []byte("NEW")},
		{Offset: 20, Length: 9980},
	}
	out, err := spliceFile(t.Context(), root, coreprotocol.FileSpliceRequest{Path: path, Version: got.Version, Pieces: pieces})
	if err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	want := text[:10] + "NEW" + text[20:]
	if !bytes.Equal(data, []byte(want)) || out.Total != int64(len(want)) || out.Version == got.Version {
		t.Fatalf("spliced file is wrong: %d bytes, version %q", len(data), out.Version)
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != before.Mode().Perm() {
		t.Fatalf("the save changed the file's permissions to %v", info.Mode().Perm())
	}
	if entries, _ := os.ReadDir(root); len(entries) != 1 {
		t.Fatal("the save left a temporary file behind")
	}
	// The old version no longer matches.
	_, err = spliceFile(t.Context(), root, coreprotocol.FileSpliceRequest{Path: path, Version: got.Version, Pieces: pieces})
	if fault, ok := errors.AsType[*coreprotocol.Fault](err); !ok || fault.Code != coreprotocol.FaultFileChanged {
		t.Fatalf("a save over a changed file gave %v", err)
	}
	if again, _ := os.ReadFile(path); !bytes.Equal(again, data) {
		t.Fatal("a refused save changed the file")
	}
	// A piece outside the file is refused.
	_, err = spliceFile(t.Context(), root, coreprotocol.FileSpliceRequest{Path: path, Version: out.Version,
		Pieces: []coreprotocol.FileSplicePiece{{Offset: 5, Length: out.Total}}})
	if err == nil {
		t.Fatal("a piece past the end of the file was accepted")
	}
	// A read with an old version reports the change.
	_, err = readFileRange(t.Context(), root, coreprotocol.FileRangeRequest{Path: path, Limit: 1, Version: got.Version})
	if fault, ok := errors.AsType[*coreprotocol.Fault](err); !ok || fault.Code != coreprotocol.FaultFileChanged {
		t.Fatalf("a read with an old version gave %v", err)
	}
	// Paths outside the workspace need the external flag.
	outside := filepath.Join(t.TempDir(), "other.md")
	if err := os.WriteFile(outside, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readFileRange(t.Context(), root, coreprotocol.FileRangeRequest{Path: outside, Limit: 1}); err == nil {
		t.Fatal("a project read escaped the workspace")
	}
	if r, err := readFileRange(t.Context(), root, coreprotocol.FileRangeRequest{Path: outside, Limit: 1, External: true}); err != nil || string(r.Data) != "x" {
		t.Fatalf("external read: %q %v", r.Data, err)
	}
}

func TestHostIndexTransmitsPositionsNotPages(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "large.md")
	line := []byte("# Heading\n\nText \xe2\x98\x85\n\n")
	data := bytes.Repeat(line, (18<<20)/len(line))
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	first, err := readFileRange(t.Context(), root, coreprotocol.FileRangeRequest{Path: path, Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	req := coreprotocol.FileRangeRequest{Path: path, Version: first.Version, Index: fileindex.NewScanner(fileindex.Markdown)}
	var calls int
	for req.Offset < first.Total {
		got, err := readFileRange(t.Context(), root, req)
		if err != nil {
			t.Fatal(err)
		}
		calls++
		if got.Index == nil || len(got.Data) != 0 || len(got.Index.Points) == 0 || got.Msgsize() > 128<<10 {
			t.Fatalf("unexpected index payload: %d bytes", got.Msgsize())
		}
		for _, cp := range got.Index.Points {
			if !bytes.HasPrefix(data[cp.Offset:], []byte("# Heading")) && !bytes.HasPrefix(data[cp.Offset:], []byte("Text")) {
				t.Fatalf("bad block at %d", cp.Offset)
			}
		}
		for _, end := range got.Index.Ends {
			req.Offset = min(first.Total, req.Offset+coreprotocol.MaxRangeRead)
			if end != int64(bytes.Count(data[:req.Offset], []byte("\n"))) {
				t.Fatalf("bad cumulative lines at %d", req.Offset)
			}
		}
		req.Index = &got.Index.Next
	}
	if calls != 2 {
		t.Fatalf("got %d calls", calls)
	}
	req.Offset = 0
	if _, err := readFileRange(t.Context(), root, req); err == nil {
		t.Fatal("accepted an unrelated continuation")
	}
}
