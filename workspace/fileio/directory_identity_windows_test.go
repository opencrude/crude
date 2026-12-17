package fileio

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestDirectoryIdentityWindowsDoesNotRequireListing(t *testing.T) {
	dir := identityTestDirectory(t)
	child := filepath.Join(dir, "project")
	if err := os.Mkdir(child, 0700); err != nil {
		t.Fatal(err)
	}
	want := requireDirectoryIdentity(t, child)
	for _, path := range []string{dir, child} {
		t.Run(filepath.Base(path), func(t *testing.T) {
			name, err := windows.UTF16PtrFromString(path)
			if err != nil {
				t.Fatal(err)
			}
			listing, err := windows.CreateFile(name, windows.FILE_LIST_DIRECTORY, 0, nil,
				windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = windows.CloseHandle(listing) }()
			if _, err := os.ReadDir(path); !errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
				t.Fatalf("fixture did not block a directory listing: %v", err)
			}
			if got := requireDirectoryIdentity(t, child); got != want {
				t.Fatalf("listing lock changed the observed native identity: %q, want %q", got, want)
			}
		})
	}
}

func TestDirectoryIdentityWindowsShortName(t *testing.T) {
	dir := identityTestDirectory(t)
	long := filepath.Join(dir, "ordinary directory with a long name")
	if err := os.Mkdir(long, 0700); err != nil {
		t.Fatal(err)
	}
	want := requireDirectoryIdentity(t, long)
	pointer, err := windows.UTF16PtrFromString(long)
	if err != nil {
		t.Fatal(err)
	}
	buffer := make([]uint16, 32768)
	n, err := windows.GetShortPathName(pointer, &buffer[0], uint32(len(buffer)))
	if err != nil || n == 0 || int(n) >= len(buffer) {
		t.Fatalf("short name: %d, %v", n, err)
	}
	short := windows.UTF16ToString(buffer[:n])
	if strings.EqualFold(short, long) {
		t.Skip("8.3 names disabled on this volume")
	}
	if got := requireDirectoryIdentity(t, short); got != want {
		t.Fatalf("short-name alias changed identity: %q -> %q", want, got)
	}
}

func TestDirectoryIdentityWindowsJunction(t *testing.T) {
	dir := identityTestDirectory(t)
	child := filepath.Join(dir, "child")
	if err := os.Mkdir(child, 0700); err != nil {
		t.Fatal(err)
	}
	junction := filepath.Join(filepath.Dir(dir), "junction")
	command := exec.Command("cmd.exe", "/d", "/c", "mklink", "/J", junction, dir)
	if output, err := command.CombinedOutput(); err != nil {
		t.Skipf("junction unavailable: %v: %s", err, output)
	}
	t.Cleanup(func() {
		if err := os.Remove(junction); err != nil {
			t.Error(err)
		}
	})
	for _, path := range []string{junction, filepath.Join(junction, "child")} {
		if id, err := DirectoryIdentity(path); err == nil || id != "" {
			t.Fatalf("junction path %q returned %q, %v", path, id, err)
		}
	}
}

func TestDirectoryIdentityWindowsRejectsAmbiguousPaths(t *testing.T) {
	dir := identityTestDirectory(t)
	for _, path := range []string{
		dir + ".", dir + " ", dir + ":stream",
		`\\?\` + dir, `\\.\` + dir, `//?/` + filepath.ToSlash(dir),
		`C:directory`, `\directory`,
	} {
		if id, err := DirectoryIdentity(path); err == nil || id != "" {
			t.Fatalf("ambiguous path %q returned %q, %v", path, id, err)
		}
	}
}

func TestDirectoryIdentityWindowsVolumeCapabilities(t *testing.T) {
	basic := windows.ByHandleFileInformation{VolumeSerialNumber: 0x12345678, FileIndexHigh: 1, FileIndexLow: 0x89abcdef,
		CreationTime: windows.Filetime{HighDateTime: 0x1a8e7e2, LowDateTime: 0xeff8c000}}
	var id directoryFileIDInfo
	id.VolumeSerialNumber = 0x123456789abcdef0
	id.FileID[0], id.FileID[15] = 1, 2
	if got, err := windowsDirectoryIdentity(&basic, id, "", false, true); err != nil || got != "windows:v1:123456789abcdef0:01000000000000000000000000000002:1a8e7e2eff8c000" {
		t.Fatalf("full identity: %q, %v", got, err)
	}
	for _, fs := range []string{"FAT", "FAT32", "exFAT"} {
		if got, err := windowsDirectoryIdentity(&basic, directoryFileIDInfo{}, fs, false, true); err != nil || got != "windows:byhandle:v1:12345678:189abcdef:1a8e7e2eff8c000" {
			t.Fatalf("%s: %q, %v", fs, got, err)
		}
	}
	for _, fs := range []string{"ReFS", "9P", "unknown", ""} {
		if got, err := windowsDirectoryIdentity(&basic, directoryFileIDInfo{}, fs, false, true); err == nil || got != "" {
			t.Errorf("%q accepted a truncated ID: %q", fs, got)
		}
	}
	for i := range id.FileID {
		id.FileID[i] = 0xff
	}
	if got, err := windowsDirectoryIdentity(&basic, id, "", false, true); err == nil || got != "" {
		t.Fatalf("accepted sentinel: %q", got)
	}
	root := basic
	root.FileIndexHigh, root.FileIndexLow = 0, 0
	if got, err := windowsDirectoryIdentity(&root, id, "exFAT", true, true); err != nil || got != "windows:byhandle:v1:12345678:0:1a8e7e2eff8c000" {
		t.Fatalf("volume root: %q, %v", got, err)
	}
	for name, mutate := range map[string]func(*windows.ByHandleFileInformation){
		"zero volume":   func(b *windows.ByHandleFileInformation) { b.VolumeSerialNumber = 0 },
		"zero child":    func(b *windows.ByHandleFileInformation) { *b = root },
		"sentinel":      func(b *windows.ByHandleFileInformation) { b.FileIndexHigh, b.FileIndexLow = 0xffffffff, 0xffffffff },
		"missing birth": func(b *windows.ByHandleFileInformation) { b.CreationTime = windows.Filetime{} },
		"future birth":  func(b *windows.ByHandleFileInformation) { b.CreationTime.HighDateTime = 0x7fffffff },
	} {
		candidate := basic
		mutate(&candidate)
		if got, err := windowsDirectoryIdentity(&candidate, id, "FAT32", false, true); err == nil || got != "" {
			t.Errorf("%s: accepted %q", name, got)
		}
	}
}

func TestDirectoryIdentityWindowsReadsFileIdInfo(t *testing.T) {
	dir := identityTestDirectory(t)
	h, err := OpenDirectoryMetadata(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	var id directoryFileIDInfo
	var basic windows.ByHandleFileInformation
	handle := windows.Handle(h.Fd())
	if err := windows.GetFileInformationByHandle(handle, &basic); err != nil {
		t.Fatal(err)
	}
	got := requireDirectoryIdentity(t, dir)
	if err := windows.GetFileInformationByHandleEx(handle, windows.FileIdInfo, (*byte)(unsafe.Pointer(&id)), uint32(unsafe.Sizeof(id))); err == nil {
		want := fmt.Sprintf("windows:v1:%x:%x:%x", id.VolumeSerialNumber, id.FileID, filetimeTicks(basic.CreationTime))
		if got != want {
			t.Fatalf("native ID %q was shortened to %q", want, got)
		}
	} else if !strings.HasPrefix(got, "windows:byhandle:v1:") {
		t.Fatalf("unexpected fallback %q after %v", got, err)
	}
}

func TestDirectoryIdentityWindowsWaitsOutFATBirthTick(t *testing.T) {
	// Exercise the FAT guard on ordinary NTFS CI hosts too. A replacement
	// created after the observation must fall in a different 10 ms bucket.
	var now windows.Filetime
	windows.GetSystemTimeAsFileTime(&now)
	const tick = 100000 // 10 ms in FILETIME units
	birth := filetimeTicks(now) / tick * tick
	basic := windows.ByHandleFileInformation{
		VolumeSerialNumber: 1, FileIndexLow: 123,
		CreationTime: windows.Filetime{LowDateTime: uint32(birth), HighDateTime: uint32(birth >> 32)},
	}
	if _, err := windowsDirectoryIdentity(&basic, directoryFileIDInfo{}, "exFAT", false, true); err != nil {
		t.Fatal(err)
	}
	windows.GetSystemTimeAsFileTime(&now)
	if filetimeTicks(now)/tick <= birth/tick {
		t.Fatal("returned a grant while the same creation tick could still be reused")
	}
}

func TestDirectoryIdentityWindowsRecycledSlots(t *testing.T) {
	dir := identityTestDirectory(t)
	if !strings.HasPrefix(requireDirectoryIdentity(t, dir), "windows:byhandle:") {
		t.Skip("requires a FAT-family volume")
	}
	// Windows initially advances to fresh entries, even for the same name.
	// Exercise reuse after the first directory block fills on a fast disk.
	slot := filepath.Join(dir, "slot")
	for range 350 {
		if err := os.Mkdir(slot, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(slot); err != nil {
			t.Fatal(err)
		}
	}
	seen := make(map[string]bool)
	for range 12 {
		if err := os.Mkdir(slot, 0700); err != nil {
			t.Fatal(err)
		}
		id := requireDirectoryIdentity(t, slot)
		if seen[id] {
			t.Fatalf("recycled directory slot inherited a previous folder's identity %s", id)
		}
		seen[id] = true
		if err := os.Remove(slot); err != nil {
			t.Fatal(err)
		}
	}
}
