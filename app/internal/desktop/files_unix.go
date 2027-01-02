//go:build !windows

package desktop

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

// Desktop files belong to the OS user, not the selected Crude data profile.
func desktopDir() (string, error) {
	home := os.Getenv("HOME")
	if !filepath.IsAbs(home) {
		return "", errors.New("set HOME to your home folder")
	}
	if runtime.GOOS == "darwin" {
		return filepath.Join(home, "Library", "Application Support", "Crude"), nil
	}
	root := os.Getenv("XDG_DATA_HOME")
	if !filepath.IsAbs(root) {
		root = filepath.Join(home, ".local", "share")
	}
	return filepath.Join(root, "crude"), nil
}

func (i installation) fonts(ctx context.Context, state *manifest) error {
	dir := filepath.Join(filepath.Dir(i.dir), "fonts", "CrudeRTL")
	if runtime.GOOS == "darwin" {
		dir = filepath.Join(os.Getenv("HOME"), "Library", "Fonts")
	}
	var result error
	changed := false
	for _, name := range slices.Concat(bundledLicenses, []string{"CrudeRTL-Regular.ttf", "CrudeRTL-Bold.ttf"}) {
		key, path := "font/"+name, filepath.Join(dir, name)
		if runtime.GOOS == "darwin" && strings.HasPrefix(name, "LICENSE-") {
			path = filepath.Join(i.dir, name)
		}
		if strings.HasSuffix(name, ".ttf") {
			if installed, err := readRegular(path); err == nil && olderFace(bundled("fonts/"+name), installed) {
				continue
			}
		}
		// Earlier Linux window installers predate the ownership record.
		// Adopt only the exact shipped preimages, never a user's custom font.
		if state.Files[key] == "" && strings.HasSuffix(name, ".ttf") {
			if data, err := readRegular(path); err == nil {
				sum := digest(data)
				switch sum {
				case "c8a8993148c06b915d6ab7ab888567b4d868a209f2fa53390d9eede9d20ef024",
					"e39e632bb7bac3fe02c8f10502da28303981f4336d5e3395bfc36038ac201ccc",
					"9a082c0afdf4347e47d26691792757c0c2f4d165de0858023b33311cc66a4012",
					"8a49516f29f1af6cfc6ee7c7bfca482efd5f85d623d02d365ab337fb6785cb85":
					state.Files[key] = sum
				}
			}
		}
		updated, err := state.file(key, path, bundled("fonts/"+name), 0644, false)
		changed = changed || updated
		result = errors.Join(result, err)
	}
	if changed && runtime.GOOS != "darwin" {
		result = errors.Join(result, refresh(ctx, "fc-cache", "-f", dir))
	}
	return result
}

// Refresh only the directory we changed. Desktop helpers are optional and
// a broken cache service must not hold up the editor indefinitely.
func refresh(ctx context.Context, name string, args ...string) error {
	path, err := exec.LookPath(name)
	if err != nil || !filepath.IsAbs(path) {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.WaitDelay = time.Second
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	return nil
}

func quoteShell(path string) string {
	return "'" + strings.ReplaceAll(path, "'", `'\''`) + "'"
}

// Open resolves the entire selection before launching anything. No selected
// file is interpreted as a CLI option, a command or a list of newline tokens.
func Open(ctx context.Context, program string, selection []string) error {
	if len(selection) == 0 {
		return errors.New("select a local file or folder to open")
	}
	paths := make([]string, len(selection))
	for n, name := range selection {
		if name == "" || strings.Contains(name, "://") && !filepath.IsAbs(name) {
			return errors.New("select a local file or folder to open")
		}
		path, err := filepath.Abs(name)
		if err != nil {
			return err
		}
		info, err := os.Stat(path)
		if err != nil {
			return err
		}
		if !info.IsDir() && !info.Mode().IsRegular() {
			return fmt.Errorf("not a file or folder: %s", path)
		}
		paths[n] = path
	}
	return openWindows(ctx, program, "--", paths, nil)
}

// StartWindow opens a single local shell. Only an opaque ticket, not the
// workspace, file name or any text, is passed through the terminal launcher.
func StartWindow(ctx context.Context, program, ticket string, env []string) error {
	return openWindows(ctx, program, "--window-ticket", []string{ticket}, env)
}
