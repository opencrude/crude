package releaseupdate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"unsafe"

	"github.com/go-ole/go-ole"
	"github.com/go-ole/go-ole/oleutil"
	"golang.org/x/sys/windows"
)

func installWindow(ctx context.Context, local, bin string, pins setupPins) error {
	// A transient font lookup or unavailable download must not change the
	// profile. The specified order applies as soon as the faces are available.
	fonts := filepath.Join(local, `Microsoft\Windows\Fonts`)
	fontErr := installFonts(ctx, bin, fonts, pins)
	fragment := filepath.Join(local, `Microsoft\Windows Terminal\Fragments\Crude\crude.json`)
	if err := writeProfile(fragment, bin, pins); err != nil {
		return errors.Join(fontErr, err)
	}
	terminal := filepath.Join(local, `Microsoft\WindowsApps\wt.exe`)
	if _, err := os.Stat(terminal); err != nil {
		terminal, err = exec.LookPath("wt.exe")
		if err != nil || !filepath.IsAbs(terminal) {
			return errors.Join(fontErr, errors.New("install Windows Terminal to open the Crude profile"))
		}
	}
	programs, err := windows.KnownFolderPath(windows.FOLDERID_Programs, 0)
	if err != nil {
		return errors.Join(fontErr, err)
	}
	return errors.Join(fontErr, writeShortcut(filepath.Join(programs, "Crude.lnk"), terminal, bin, pins.GUID))
}

func writeProfile(path, bin string, pins setupPins) error {
	profile := map[string]any{
		"guid": pins.GUID, "name": "Crude", "elevate": false, "closeOnExit": "graceful", "startingDirectory": "%USERPROFILE%",
		"commandline": `"` + filepath.Join(bin, "crude.exe") + `"`, "icon": filepath.Join(bin, "crude-icon.ico"),
		"font": map[string]any{"face": pins.ProfileFace, "size": pins.ProfileSize},
	}
	data, err := json.MarshalIndent(map[string]any{"profiles": []any{profile}}, "", "  ")
	if err != nil {
		return err
	}
	return publishWindowFile(path, func(temp string) error { return os.WriteFile(temp, data, 0600) })
}

// Both files are read by the shell while installing. Publish complete files,
// never load a pre-existing shortcut as a template for a new one.
func publishWindowFile(path string, write func(string) error) error {
	dir := filepath.Dir(path)
	if err := checkSetupDirectory(dir); err != nil {
		return err
	}
	if info, err := os.Lstat(path); err == nil && !info.Mode().IsRegular() {
		return fmt.Errorf("cannot replace %s", path)
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	work, err := os.MkdirTemp(dir, ".crude-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	temp := filepath.Join(work, filepath.Base(path))
	if err := write(temp); err != nil {
		return err
	}
	return os.Rename(temp, path)
}

func writeShortcut(path, terminal, bin, guid string) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED); err != nil && !errors.Is(err, windows.Errno(1)) {
		return err
	}
	defer windows.CoUninitialize()
	object, err := oleutil.CreateObject("WScript.Shell")
	if err != nil {
		return err
	}
	defer object.Release()
	shell, err := object.QueryInterface(ole.IID_IDispatch)
	if err != nil {
		return err
	}
	defer shell.Release()
	home, err := windows.KnownFolderPath(windows.FOLDERID_Profile, 0)
	if err != nil {
		return err
	}
	return publishWindowFile(path, func(temp string) error {
		value, err := oleutil.CallMethod(shell, "CreateShortcut", temp)
		if err != nil {
			return err
		}
		defer func() { _ = value.Clear() }()
		link := value.ToIDispatch()
		if link == nil {
			return errors.New("could not create the Start menu shortcut")
		}
		for _, prop := range [][2]string{
			{"TargetPath", terminal}, {"Arguments", `-w -1 --maximized new-tab -p "` + guid + `" -- "` + filepath.Join(bin, "crude.exe") + `"`},
			{"WorkingDirectory", home}, {"Description", "Editor, terminals and AI agents in one window"}, {"IconLocation", filepath.Join(bin, "crude-icon.ico") + ",0"},
		} {
			v, err := oleutil.PutProperty(link, prop[0], prop[1])
			if err != nil {
				return err
			}
			if v != nil {
				_ = v.Clear()
			}
		}
		v, err := oleutil.CallMethod(link, "Save")
		if v != nil {
			_ = v.Clear()
		}
		return err
	})
}

func broadcastChange(message uintptr, section string) {
	var text *uint16
	if section != "" {
		text, _ = windows.UTF16PtrFromString(section)
	}
	proc := windows.NewLazySystemDLL("user32.dll").NewProc("SendMessageTimeoutW")
	if proc.Find() == nil {
		_, _, _ = proc.Call(0xffff, message, 0, uintptr(unsafe.Pointer(text)), 2, 1000, 0)
	}
}

func installGit(ctx context.Context, home string, pins setupPins) error {
	work, err := os.MkdirTemp(home, ".git-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	url := pins.GitReleaseURL + "/" + pins.GitAsset
	setup := filepath.Join(work, pins.GitAsset)
	if err := fetchPinned(ctx, url, setup, pins.GitSHA256, 256<<20); err != nil {
		return err
	}
	stage := filepath.Join(work, "git")
	unpack := exec.CommandContext(ctx, setup, "-o"+stage, "-y")
	unpack.Dir = work
	unpack.SysProcAttr = hiddenProcAttr()
	if err := unpack.Run(); err != nil {
		return err
	}
	probe := exec.CommandContext(ctx, filepath.Join(stage, `bin\bash.exe`), "--version")
	probe.Dir = stage
	probe.SysProcAttr = hiddenProcAttr()
	out, err := probe.Output()
	if err != nil {
		return err
	}
	if !strings.HasPrefix(string(out), "GNU bash") {
		return errors.New("the Git Bash version check failed")
	}
	// Do not replace a Git tree that appeared while we downloaded the package.
	return os.Rename(stage, filepath.Join(home, "git"))
}

func fetchPinned(ctx context.Context, url, path, want string, limit int64) error {
	got, err := fetch(ctx, url, path, limit)
	if err != nil {
		return err
	}
	if !strings.EqualFold(got, want) {
		return fmt.Errorf("the checksum for %s does not match", filepath.Base(path))
	}
	return nil
}
