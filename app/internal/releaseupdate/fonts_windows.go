package releaseupdate

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

var nerdFiles = []string{"OFL.txt", "JetBrainsMonoNerdFont-Regular.ttf", "JetBrainsMonoNerdFont-Bold.ttf", "JetBrainsMonoNerdFont-Italic.ttf", "JetBrainsMonoNerdFont-BoldItalic.ttf"}

// GDI rejects long names even with the extended path prefix. Use the same
// file's short name only for loading. Registry values keep their full paths.
func fontLoadPath(path string) (*uint16, error) {
	name, err := windows.UTF16FromString(path)
	if err != nil {
		return nil, err
	}
	if len(name) <= windows.MAX_PATH {
		return &name[0], nil
	}
	extended, err := windows.UTF16PtrFromString(`\\?\` + path)
	if err != nil {
		return nil, err
	}
	var short [windows.MAX_PATH]uint16
	n, err := windows.GetShortPathName(extended, &short[0], uint32(len(short)))
	if err != nil {
		return nil, err
	}
	if n == 0 || n >= uint32(len(short)) {
		return nil, windows.ERROR_FILENAME_EXCED_RANGE
	}
	return &short[0], nil
}

func installFonts(ctx context.Context, bin, dir string, pins setupPins) error {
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
	register := func(stem, path string, rtl bool) {
		if err := registerFace(key, stem, path, rtl); err != nil {
			failures = errors.Join(failures, err)
			return
		}
		file, err := fontLoadPath(path)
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
	// An open terminal may still hold an older face. A content-named file
	// allows a new registration without replacing the open file.
	for _, style := range []string{"Regular", "Bold"} {
		stem := "CrudeRTL-" + style
		source := filepath.Join(bin, "fonts", stem+".ttf")
		data, err := os.ReadFile(source)
		if err != nil {
			failures = errors.Join(failures, err)
			continue
		}
		sum := fmt.Sprintf("%x", sha256.Sum256(data))
		target := filepath.Join(dir, stem+"-"+sum[:12]+".ttf")
		if err := installFace(work, target, sum, func(temp string) error { return os.WriteFile(temp, data, 0600) }); err != nil {
			failures = errors.Join(failures, err)
			continue
		}
		register(stem, target, true)
	}
	for _, name := range nerdFiles {
		dest := name
		if name == "OFL.txt" {
			dest = "JetBrainsMonoNerdFont-OFL.txt"
		}
		target := filepath.Join(dir, dest)
		hash := pins.FontSHA256[name]
		if err := installFace(work, target, hash, func(temp string) error { return fetchPinned(ctx, pins.FontSource+"/"+name, temp, hash, 4<<20) }); err != nil {
			return errors.Join(failures, err)
		}
		if name != "OFL.txt" {
			register(strings.TrimSuffix(name, ".ttf"), target, false)
		}
	}
	return failures
}

// Never overwrite another font or follow a font-file link. MoveFile (unlike
// Rename) also fails if a different installer wins the race to publish it.
func installFace(work, target, hash string, stage func(string) error) error {
	info, err := os.Lstat(target)
	if errors.Is(err, os.ErrNotExist) {
		temp := filepath.Join(work, filepath.Base(target))
		if err := stage(temp); err != nil {
			return err
		}
		from, _ := windows.UTF16PtrFromString(temp)
		to, _ := windows.UTF16PtrFromString(target)
		return windows.MoveFile(from, to)
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() > 4<<20 {
		return fmt.Errorf("cannot use %s", target)
	}
	f, err := os.Open(target)
	if err != nil {
		return err
	}
	defer f.Close()
	digest := sha256.New()
	if _, err := io.Copy(digest, f); err != nil {
		return err
	}
	if !strings.EqualFold(fmt.Sprintf("%x", digest.Sum(nil)), hash) {
		return fmt.Errorf("a different file already exists at %s", target)
	}
	return nil
}

func registerFace(key registry.Key, stem, path string, rtl bool) error {
	name := stem + " (TrueType)"
	current, _, err := key.GetStringValue(name)
	if err == nil {
		if strings.EqualFold(current, path) {
			return nil
		}
		// Only Crude RTL's versioned registration belongs to Crude.
		if !rtl || !strings.EqualFold(filepath.Dir(current), filepath.Dir(path)) || !strings.HasPrefix(filepath.Base(current), stem+"-") || !strings.HasSuffix(current, ".ttf") {
			return fmt.Errorf("another font is registered as %s", name)
		}
		version := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(current), stem+"-"), ".ttf")
		if len(version) != 12 || strings.Trim(version, "0123456789abcdef") != "" {
			return fmt.Errorf("another font is registered as %s", name)
		}
	} else if !errors.Is(err, registry.ErrNotExist) {
		return err
	}
	return key.SetStringValue(name, path)
}
