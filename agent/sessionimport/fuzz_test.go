package sessionimport

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// FuzzRecordMedia gives the attachment finder any record: it finds only
// attachments whose bytes decode, and never fails.
func FuzzRecordMedia(f *testing.F) {
	f.Add([]byte(`{"type":"image","source":{"type":"base64","media_type":"image/png","data":"` + redPNGData + `"}}`))
	f.Add([]byte(`{"type":"input_image","image_url":"data:image/png;base64,` + redPNGData + `"}`))
	f.Add([]byte(`{"inlineData":{"mimeType":"image/png","data":"` + redPNGData + `"}}`))
	f.Add([]byte(`{"name":"a","mime":"text/plain","data":"aGk="}`))
	f.Add([]byte(`[{"type":"file","url":"data:;base64,"}]`))
	f.Fuzz(func(t *testing.T, record []byte) {
		for _, part := range recordMedia([]json.RawMessage{record}) {
			if len(part.Data) == 0 || part.MimeType == "" {
				t.Fatalf("empty attachment %+v", part)
			}
		}
	})
}

// FuzzReadersLeaveTheSourceAlone writes any bytes as a Claude Code and a Pi
// session and reads them: a damaged session is reported or read in part,
// the reader never fails the listing, and the files do not change.
func FuzzReadersLeaveTheSourceAlone(f *testing.F) {
	for _, name := range []string{
		"claude-code/home/.claude/projects/-tmp-fx-claude-proj/008b1ba5-d343-4ace-81ab-4127bdb0c03f.jsonl",
	} {
		if data, err := os.ReadFile(filepath.Join("testdata", name)); err == nil {
			f.Add(data)
		}
	}
	f.Add([]byte(`{"type":"session","version":3,"id":"x","timestamp":"2026-01-01T00:00:00Z","cwd":"/w"}` + "\n" + `{"type":"message"`))
	f.Fuzz(func(t *testing.T, data []byte) {
		home := t.TempDir()
		claude := filepath.Join(home, ".claude", "projects", "-w", "s.jsonl")
		pi := filepath.Join(home, ".pi", "agent", "sessions", "--w--", "2026-01-01T00-00-00-000Z_s.jsonl")
		for _, path := range []string{claude, pi} {
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, data, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		catalog := homeCatalog(home)
		page, err := catalog.Page(context.Background(), Query{})
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range page.Entries {
			_, _ = catalog.Read(context.Background(), entry)
		}
		for _, path := range []string{claude, pi} {
			after, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(after, data) {
				t.Fatalf("%s changed", path)
			}
		}
	})
}
