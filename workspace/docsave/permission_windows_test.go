package docsave

import (
	"context"
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestProtectedSavePinsFileAndPreservesStreams(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sample hosts")
	if err := os.WriteFile(path, []byte("before"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path+":metadata", []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	r := Request{Path: path, ExpectedExist: true, ExpectedHash: sha256.Sum256([]byte("before")), Reason: Manual, Data: []byte("new")}
	if status, _ := updateProtectedFile(t.Context(), r); status != saved {
		t.Fatalf("save status %d", status)
	}
	after, err := os.Stat(path)
	if err != nil || !os.SameFile(before, after) {
		t.Fatal("file identity changed")
	}
	if b, err := os.ReadFile(path + ":metadata"); err != nil || string(b) != "keep" {
		t.Fatalf("metadata %q %v", b, err)
	}
	r.Data = []byte("stale")
	if status, _ := updateProtectedFile(t.Context(), r); status != changed {
		t.Fatal("did not reject stale request")
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "new" {
		t.Fatalf("bytes %q %v", b, err)
	}
}

// Use the real per-user named pipe, framing, checked commit and verification,
// without elevating the test or touching a protected system file.
func TestProtectedSavePrivatePipe(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	l, cleanup, err := permissionListener()
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	stop := context.AfterFunc(ctx, func() { _ = l.Close() })
	defer stop()
	path := filepath.Join(t.TempDir(), "example")
	if err := os.WriteFile(path, []byte("before"), 0600); err != nil {
		t.Fatal(err)
	}
	r := Request{Path: path, BufferID: "document", Revision: 2, ExpectedExist: true, ExpectedHash: sha256.Sum256([]byte("before")), Data: []byte("updated"), Reason: Manual}
	// Deny FILE_ADD_FILE on just this temporary directory. The ordinary
	// publisher cannot stage its write, but the existing file is writable
	// through its original handle without needing a UAC prompt in the test.
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	sid := user.User.Sid.String()
	sd, err := windows.SecurityDescriptorFromString("D:P(D;;0x2;;;" + sid + ")(A;OICI;FA;;;" + sid + ")")
	if err != nil {
		t.Fatal(err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(filepath.Dir(path), windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil); err != nil {
		t.Fatal(err)
	}
	service := New()
	defer service.Close()
	auto := r
	auto.Reason = AfterDelay
	result := service.Save(ctx, auto)
	if _, offered := errors.AsType[*PermissionError](result.Err); offered || !errors.Is(result.Err, os.ErrPermission) {
		t.Fatalf("autosave must report denial without offering elevation: %+v", result)
	}
	refusal := service.Save(ctx, r)
	denied, ok := errors.AsType[*PermissionError](refusal.Err)
	if !ok || refusal.Committed || denied.Digest != requestDigest(r) {
		t.Fatalf("manual save must identify the exact refused write: %+v", refusal)
	}
	digest := denied.Digest
	done := make(chan error, 1)
	go func() {
		c, err := dialPermission(ctx, l.Addr().String())
		if err == nil {
			defer c.Close()
			result := receiveSave(ctx, c, digest)
			_, err = c.Write([]byte{result})
		}
		done <- err
	}()
	conn, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	result = service.Save(context.WithValue(ctx, permissionKey{}, &permission{conn, digest}), r)
	if err := <-done; err != nil || !result.Committed || result.Err != nil {
		t.Fatalf("helper %v, result: %+v", err, result)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "updated" {
		t.Fatalf("%q %v", data, err)
	}
}
