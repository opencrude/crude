package desktop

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

func (i installation) fonts(_ context.Context, state *manifest) error {
	dir := filepath.Join(filepath.Dir(filepath.Dir(i.dir)), `Microsoft\Windows\Fonts`)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	name, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return err
	}
	if attrs, err := windows.GetFileAttributes(name); err != nil || attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return fmt.Errorf("cannot install fonts through %s", dir)
	}
	key, _, err := registry.CreateKey(registry.CURRENT_USER, `Software\Microsoft\Windows NT\CurrentVersion\Fonts`, registry.SET_VALUE|registry.QUERY_VALUE)
	if err != nil {
		return err
	}
	defer key.Close()
	changed, err := syncFaces(dir, key, func(path string) error {
		file, err := FontLoadPath(path)
		if err != nil {
			return err
		}
		n, _, _ := windows.NewLazySystemDLL("gdi32.dll").NewProc("AddFontResourceW").Call(uintptr(unsafe.Pointer(file)))
		if n == 0 {
			return errors.New("could not load Crude RTL. Sign out and sign in again")
		}
		return nil
	})
	if changed {
		_, _, _ = windows.NewLazySystemDLL("user32.dll").NewProc("SendMessageTimeoutW").Call(0xffff, 0x001d, 0, 0, 2, 1000, 0)
	}
	for _, license := range []string{"LICENSE-DejaVu", "LICENSE-Vazir-Code"} {
		_, e := state.file(license, filepath.Join(i.dir, license), bundled("fonts/"+license), 0600, false)
		err = errors.Join(err, e)
	}
	return err
}

func syncFaces(dir string, key registry.Key, load func(string) error) (bool, error) {
	changed := false
	for _, style := range []string{"Regular", "Bold"} {
		stem := "CrudeRTL-" + style
		data := bundled("fonts/" + stem + ".ttf")
		sum := digest(data)
		path := filepath.Join(dir, stem+"-"+sum[:12]+".ttf")
		current, kind, queryErr := key.GetStringValue(stem + " (TrueType)")
		if queryErr == nil && (kind != registry.SZ || !ownsRTLFace(dir, stem, current)) {
			return changed, fmt.Errorf("another font is registered as %s", stem)
		}
		if queryErr != nil && !errors.Is(queryErr, registry.ErrNotExist) {
			return changed, queryErr
		}
		before, err := readRegular(path)
		if errors.Is(err, os.ErrNotExist) {
			work, err := os.MkdirTemp(dir, ".crude-")
			if err != nil {
				return changed, err
			}
			err = InstallFace(work, path, sum, func(temp string) error { return os.WriteFile(temp, data, 0600) })
			_ = os.RemoveAll(work)
			if err != nil {
				return changed, err
			}
		} else if err != nil || digest(before) != sum {
			return changed, fmt.Errorf("cannot verify %s", path)
		}
		if before == nil || !strings.EqualFold(current, path) {
			if err := RegisterFace(key, stem, path, true); err != nil {
				return changed, err
			}
			if err := load(path); err != nil {
				// Restore only our own value so a later launch can retry.
				name := stem + " (TrueType)"
				if got, _, e := key.GetStringValue(name); e == nil && got == path {
					if current == "" || strings.EqualFold(current, path) {
						err = errors.Join(err, key.DeleteValue(name))
					} else {
						err = errors.Join(err, key.SetStringValue(name, current))
					}
				}
				return changed, err
			}
			changed = true
		}
		// Earlier installers also registered a display-name alias. Retire
		// it only after the stable name points at a usable face.
		alias := "Crude RTL " + style + " (TrueType)"
		if value, kind, err := key.GetStringValue(alias); err == nil && kind == registry.SZ && ownsRTLFace(dir, stem, value) {
			if err := key.DeleteValue(alias); err != nil {
				return changed, err
			}
			changed = true
		}
	}
	return changed, nil
}

// Only paths used by the per-user installers count as Crude registrations.
func ownsRTLFace(dir, stem, path string) bool {
	local := filepath.Clean(filepath.Join(dir, "..", "..", ".."))
	if strings.EqualFold(path, filepath.Join(local, `Crude\window\rtl-fonts`, stem+".ttf")) {
		return true
	}
	if !strings.EqualFold(filepath.Dir(path), dir) {
		return false
	}
	base := strings.ToLower(filepath.Base(path))
	stem = strings.ToLower(stem)
	if base == stem+".ttf" {
		return true
	}
	version, ok := strings.CutPrefix(base, stem+"-")
	version, ttf := strings.CutSuffix(version, ".ttf")
	return ok && ttf && len(version) == 12 && strings.Trim(version, "0123456789abcdef") == ""
}

// FontLoadPath returns a path GDI can load. GDI rejects long names even with the extended path prefix. Use the same
// file's short name only for loading. Registry values keep their full paths.
func FontLoadPath(path string) (*uint16, error) {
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

// InstallFace publishes one verified font file. Never overwrite another font or follow a font-file link. MoveFile (unlike
// Rename) also fails if a different installer wins the race to publish it.
func InstallFace(work, target, hash string, stage func(string) error) error {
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

// RegisterFace changes only an empty or Crude-owned font registration.
func RegisterFace(key registry.Key, stem, path string, rtl bool) error {
	name := stem + " (TrueType)"
	current, kind, err := key.GetStringValue(name)
	if err == nil {
		if kind != registry.SZ {
			return fmt.Errorf("another font is registered as %s", name)
		}
		if strings.EqualFold(current, path) {
			return nil
		}
		if !rtl || !ownsRTLFace(filepath.Dir(path), stem, current) {
			return fmt.Errorf("another font is registered as %s", name)
		}
	} else if !errors.Is(err, registry.ErrNotExist) {
		return err
	}
	return key.SetStringValue(name, path)
}
