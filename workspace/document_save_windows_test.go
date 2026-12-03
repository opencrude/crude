package workspace

import (
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func TestDocumentSaveWithAnotherWriterReturnsNoCommit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "note.txt")
	before := []byte("existing note")
	if err := os.WriteFile(path, before, 0600); err != nil {
		t.Fatal(err)
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(name, windows.GENERIC_WRITE, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	writer := os.NewFile(uintptr(h), path)
	defer writer.Close()
	service := NewDocumentSaveService()
	t.Cleanup(service.Close)
	req := DocumentSaveRequest{BufferID: "document", Revision: 2, Path: path, Data: []byte("edited note"), ExpectedHash: sha256.Sum256(before), ExpectedExist: true, Reason: DocumentSaveManual}
	result := service.Save(t.Context(), req)
	if !errors.Is(result.Err, windows.ERROR_SHARING_VIOLATION) || result.Committed || result.Unchanged {
		t.Fatalf("busy save: %+v", result)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != string(before) {
		t.Fatalf("busy save changed disk: %q, %v", got, err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	result = service.Save(t.Context(), req)
	if result.Err != nil || !result.Committed || result.DiskHash != sha256.Sum256(req.Data) {
		t.Fatalf("retry after writer closed: %+v", result)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != string(req.Data) {
		t.Fatalf("retry disk bytes: %q, %v", got, err)
	}
}
