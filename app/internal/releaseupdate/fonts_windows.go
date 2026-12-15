package releaseupdate

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"crude/app/internal/desktop"
)

var nerdFiles = []string{"OFL.txt", "JetBrainsMonoNerdFont-Regular.ttf", "JetBrainsMonoNerdFont-Bold.ttf", "JetBrainsMonoNerdFont-Italic.ttf", "JetBrainsMonoNerdFont-BoldItalic.ttf"}

func installFonts(ctx context.Context, dir string, pins setupPins) error {
	if err := checkSetupDirectory(dir); err != nil {
		return err
	}
	key, _, err := registry.CreateKey(registry.CURRENT_USER, `Software\Microsoft\Windows NT\CurrentVersion\Fonts`, registry.SET_VALUE|registry.QUERY_VALUE)
	if err != nil {
		return err
	}
	defer key.Close()
	work, err := os.MkdirTemp(dir, ".crude-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	var failures error
	var loaded bool
	defer func() {
		if loaded {
			broadcastChange(0x001d, "")
		}
	}() // WM_FONTCHANGE
	register := func(stem, path string) {
		if err := desktop.RegisterFace(key, stem, path, false); err != nil {
			failures = errors.Join(failures, err)
			return
		}
		file, err := desktop.FontLoadPath(path)
		if err != nil {
			failures = errors.Join(failures, err)
			return
		}
		proc := windows.NewLazySystemDLL("gdi32.dll").NewProc("AddFontResourceW")
		if proc.Find() == nil {
			n, _, _ := proc.Call(uintptr(unsafe.Pointer(file)))
			if n == 0 {
				failures = errors.Join(failures, fmt.Errorf("could not load %s. Sign out and sign in again", stem))
			} else {
				loaded = true
			}
		}
	}
	for _, name := range nerdFiles {
		dest := name
		if name == "OFL.txt" {
			dest = "JetBrainsMonoNerdFont-OFL.txt"
		}
		target := filepath.Join(dir, dest)
		hash := pins.FontSHA256[name]
		if err := desktop.InstallFace(work, target, hash, func(temp string) error { return fetchPinned(ctx, pins.FontSource+"/"+name, temp, hash, 4<<20) }); err != nil {
			return errors.Join(failures, err)
		}
		if name != "OFL.txt" {
			register(strings.TrimSuffix(name, ".ttf"), target)
		}
	}
	return failures
}
