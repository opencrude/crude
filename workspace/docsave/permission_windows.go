package docsave

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"crude/workspace/document"
	"crude/workspace/fileio"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

const pipePrefix = `\\.\pipe\crude-save-`

func permissionListener() (net.Listener, func(), error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, nil, err
	}
	l, err := winio.ListenPipe(pipePrefix+rand.Text(), &winio.PipeConfig{
		SecurityDescriptor: "D:P(D;;GA;;;NU)(A;;GA;;;" + user.User.Sid.String() + ")",
	})
	return l, func() { _ = l.Close() }, err
}

func dialPermission(ctx context.Context, address string) (net.Conn, error) {
	if !strings.HasPrefix(address, pipePrefix) || strings.ContainsAny(address[len(pipePrefix):], `\/`) {
		return nil, windows.ERROR_INVALID_NAME
	}
	return winio.DialPipeAccessImpLevel(ctx, address, windows.GENERIC_READ|windows.GENERIC_WRITE, winio.PipeImpLevelAnonymous)
}

func launchHelper(_ context.Context, exe, address, digest string) error {
	verb, _ := windows.UTF16PtrFromString("runas")
	program, err := windows.UTF16PtrFromString(exe)
	if err != nil {
		return err
	}
	args, err := windows.UTF16PtrFromString(windows.ComposeCommandLine([]string{helperFlag, address, digest}))
	if err != nil {
		return err
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED|windows.COINIT_DISABLE_OLE1DDE); err == nil {
		defer windows.CoUninitialize()
	}
	return windows.ShellExecute(0, verb, program, args, nil, windows.SW_HIDE)
}

func safeTarget(r Request) bool {
	// No UNC, device namespaces or alternate streams. The checked Windows
	// publisher additionally verifies access metadata and attributes.
	return len(filepath.VolumeName(r.Path)) == 2 && !strings.Contains(r.Path[2:], ":")
}

// Windows system files can belong to SYSTEM rather than the administrator.
// Keep the original file object (ACL, owner and alternate streams included).
// Pin the default stream against all other opens, verify its preimage and
// restore it through that same handle on failure. Never truncate on open.
func updateProtectedFile(ctx context.Context, r Request) (byte, bool) {
	if !r.ExpectedExist {
		return 0, false
	}
	path, err := windows.UTF16PtrFromString(r.Path)
	if err != nil {
		return refused, true
	}
	info, err := os.Lstat(r.Path)
	if err != nil || !info.Mode().IsRegular() {
		return changed, true
	}
	h, err := windows.CreateFile(path, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return refused, true
	}
	f := os.NewFile(uintptr(h), r.Path)
	defer f.Close()
	var attrs windows.ByHandleFileInformation
	held, err := f.Stat()
	if err != nil || !os.SameFile(info, held) || windows.GetFileInformationByHandle(h, &attrs) != nil || attrs.NumberOfLinks != 1 || attrs.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 || fileio.CheckDirectoryNoSymlinks(filepath.Dir(r.Path)) != nil {
		return refused, true
	}
	before, err := io.ReadAll(io.LimitReader(f, document.MaxBytes+1))
	if err != nil || len(before) > document.MaxBytes || sha256.Sum256(before) != r.ExpectedHash {
		return changed, true
	}
	if ctx.Err() != nil {
		return refused, true
	}
	if writeAndVerify(f, r.Data) {
		return saved, true
	}
	if writeAndVerify(f, before) {
		return refused, true
	}
	return unknown, true
}

func writeAndVerify(f *os.File, data []byte) bool {
	if _, err := f.WriteAt(data, 0); err != nil || f.Truncate(int64(len(data))) != nil || f.Sync() != nil {
		return false
	}
	got := make([]byte, len(data))
	_, err := f.ReadAt(got, 0)
	return err == nil && bytes.Equal(got, data)
}
