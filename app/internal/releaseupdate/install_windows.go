package releaseupdate

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"crude/app/internal/desktop"
	"crude/app/internal/winaccess"
	"crude/internal/buildinfo"
)

// setupPins is supplied by the release build, never by the invoking directory.
type setupPins struct {
	FontSource, GUID, ProfileFace      string
	ProfileSize                        int
	FontSHA256                         map[string]string
	GitAsset, GitReleaseURL, GitSHA256 string
}

// InstallForUser installs the current release without fetching or executing a
// PowerShell script. A source build cannot enroll itself in automatic updates.
func InstallForUser(quiet, hasBash bool) int {
	if buildinfo.Development() || setupPayload == "" {
		fmt.Fprintln(os.Stderr, "Download the Windows release to install Crude.")
		return 1
	}
	local, err := windows.KnownFolderPath(windows.FOLDERID_LocalAppData, 0)
	if err != nil {
		fmt.Fprintln(os.Stderr, "Windows could not find your local app folder.")
		return 1
	}
	home := filepath.Join(local, "Crude")
	bin := filepath.Join(home, "bin")
	fmt.Printf("Install Crude %s for this user in %s.\n", buildinfo.Version, bin)
	fmt.Println("Setup adds Crude to your PATH, File Explorer and Windows Terminal. It downloads missing fonts and Git Bash.")
	fmt.Println("Crude changes files and runs commands. Back up important work before you use it.")
	if !quiet {
		input := bufio.NewReader(os.Stdin)
		fmt.Print("Install? [y/N] ")
		answer, _ := input.ReadString('\n')
		switch strings.ToLower(strings.TrimSpace(answer)) {
		case "yes", "y":
		default:
			return 1
		}
		defer func() { fmt.Print("Press Enter to close."); _, _ = input.ReadString('\n') }()
	}
	source, err := os.Executable()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	pins, err := installProgram(bin, source, setupPayload, addUserPath)
	for !quiet && winaccess.Retry(home, err) {
		pins, err = installProgram(bin, source, setupPayload, addUserPath)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "Could not install Crude:", err)
		return 1
	}
	broadcastChange(0x001a, "Environment") // WM_SETTINGCHANGE
	fmt.Println("Installed", filepath.Join(bin, "crude.exe"))
	ctx, cancel := context.WithTimeout(context.Background(), updateInstallTimeout)
	defer cancel()
	if err := desktop.Apply(ctx, filepath.Join(bin, "crude.exe"), desktop.Sync); err != nil {
		fmt.Fprintln(os.Stderr, "Run crude --desktop install to repair desktop integration:", err)
	}
	if err := installWindow(ctx, local, bin, pins); err != nil {
		fmt.Fprintln(os.Stderr, "Windows Terminal setup:", err)
	}
	if !hasBash {
		if err := installGit(ctx, home, pins); err != nil {
			fmt.Fprintln(os.Stderr, "Could not add Git Bash. Install Git for Windows to use it:", err)
		}
	}
	fmt.Println("Restart Windows Terminal. Open the Crude profile or run crude.")
	return 0
}

func checkSetupDirectory(dir string) error {
	if !filepath.IsAbs(dir) || strings.ContainsAny(dir, ";\r\n") {
		return errors.New("invalid installation folder")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	path, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return err
	}
	attrs, err := windows.GetFileAttributes(path)
	if err != nil {
		return err
	}
	if attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return fmt.Errorf("cannot install through a directory link: %s", dir)
	}
	return nil
}

// installProgram holds the same exclusive lock as install.ps1. Everything is
// staged before the first replacement. The executable is published last.
func installProgram(bin, source, payload string, addPath func(string) error) (pins setupPins, err error) {
	if err = checkSetupDirectory(filepath.Dir(bin)); err != nil {
		return pins, err
	}
	if err = checkSetupDirectory(bin); err != nil {
		return pins, err
	}
	lockPath := filepath.Join(bin, ".crude-install.lock")
	if info, err := os.Lstat(lockPath); err == nil && !info.Mode().IsRegular() {
		return pins, errors.New("invalid installer lock")
	} else if errors.Is(err, os.ErrNotExist) {
		if _, err := os.Lstat(filepath.Join(bin, "crude.exe")); !errors.Is(err, os.ErrNotExist) {
			return pins, errors.New("this copy is not managed by the Crude installer. Update it with its original installer")
		}
	}
	name, err := windows.UTF16PtrFromString(lockPath)
	if err != nil {
		return pins, err
	}
	lock, err := windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil, windows.OPEN_ALWAYS, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return pins, fmt.Errorf("cannot lock the install folder. Close other installers and try again: %w", err)
	}
	defer func() { _ = windows.CloseHandle(lock) }()
	root, err := os.OpenRoot(bin)
	if err != nil {
		return pins, err
	}
	defer root.Close()
	entries, err := os.ReadDir(bin)
	if err != nil {
		return pins, err
	}
	for _, entry := range entries {
		if entry.IsDir() && strings.HasPrefix(entry.Name(), ".crude-install-") {
			if marker, err := root.Lstat(filepath.Join(entry.Name(), "finished")); err != nil || !marker.Mode().IsRegular() {
				return pins, fmt.Errorf("inspect the interrupted setup in %s before installing", entry.Name())
			}
			cleanFinishedInstall(root, entry.Name(), true)
		}
	}
	work, err := os.MkdirTemp(bin, ".crude-install-")
	if err != nil {
		return pins, err
	}
	stage := filepath.Base(work)
	retain := false
	defer func() {
		if retain {
			return
		}
		if err == nil {
			// The replaced executable can still be running. Leave a busy
			// backup with its marker; the next setup removes it.
			cleanFinishedInstall(root, stage, false)
		} else {
			// A stage without its marker stops every later setup, so wait
			// out a short lock on a program that verifyProgram just ran.
			_ = removeSettled(root, stage, true)
		}
	}()
	var files []string
	files, pins, err = unpackSetup(root, stage, payload)
	if err != nil {
		return pins, err
	}
	exe := filepath.Join(stage, "new", "crude.exe")
	src, err := os.Open(source)
	if err != nil {
		return pins, err
	}
	defer src.Close()
	if err = writeStaged(root, exe, src); err != nil {
		return pins, err
	}
	if err = verifyProgram(filepath.Join(bin, exe)); err != nil {
		return pins, err
	}
	files = append(files, "crude.exe")
	type replacement struct {
		Path     string
		Existing bool
	}
	var changes []replacement
	for _, path := range files {
		if err = root.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return pins, err
		}
		info, e := root.Lstat(path)
		if e != nil && !errors.Is(e, os.ErrNotExist) {
			return pins, e
		}
		if e == nil && !info.Mode().IsRegular() {
			return pins, fmt.Errorf("cannot replace %s", path)
		}
		if e == nil && path == "crude.exe" {
			if same, e := src.Stat(); e == nil && os.SameFile(info, same) {
				continue
			}
		}
		changes = append(changes, replacement{path, e == nil})
	}
	journal, err := json.Marshal(changes)
	if err != nil {
		return pins, err
	}
	if err = writeStaged(root, filepath.Join(stage, "transaction.json"), bytes.NewReader(journal)); err != nil {
		return pins, err
	}
	var applied []replacement
	defer func() {
		if err == nil {
			return
		}
		for _, change := range slices.Backward(applied) {
			backup := filepath.Join(stage, "old", change.Path)
			if e := root.Rename(change.Path, filepath.Join(stage, "new", change.Path)); e != nil && !errors.Is(e, os.ErrNotExist) {
				retain = true
				err = errors.Join(err, e)
				continue
			}
			if change.Existing {
				if e := root.Rename(backup, change.Path); e != nil {
					retain = true
					err = errors.Join(err, e)
				}
			}
		}
		if retain {
			err = fmt.Errorf("%w. Recovery files: %s", err, work)
		}
	}()
	for _, c := range changes {
		if c.Existing {
			backup := filepath.Join(stage, "old", c.Path)
			if err = root.MkdirAll(filepath.Dir(backup), 0700); err != nil {
				return pins, err
			}
			if err = root.Rename(c.Path, backup); err != nil {
				return pins, err
			}
		}
		applied = append(applied, c)
		if err = root.Rename(filepath.Join(stage, "new", c.Path), c.Path); err != nil {
			return pins, err
		}
	}
	if err = addPath(bin); err != nil {
		return pins, err
	}
	_ = root.WriteFile(filepath.Join(stage, "finished"), nil, 0600)
	return pins, nil
}

// A running image can keep its backup open. Remove the completion marker
// last so another setup never mistakes an in-use backup for a failed commit.
// With settle, a short lock is waited out (see removeSettled).
func cleanFinishedInstall(root *os.Root, stage string, settle bool) {
	dir, err := root.Open(stage)
	if err != nil {
		return
	}
	entries, err := dir.ReadDir(-1)
	_ = dir.Close()
	if err != nil {
		return
	}
	for _, item := range entries {
		if item.Name() != "finished" {
			if err := removeSettled(root, filepath.Join(stage, item.Name()), settle); err != nil {
				return
			}
		}
	}
	_ = root.Remove(filepath.Join(stage, "finished"))
	_ = root.Remove(stage)
}

// removeSettled removes path below root. Windows can refuse to delete a
// program for a short time after its process exits, while the system or an
// antivirus scanner still holds the file. With settle, such a refusal is
// tried again for about one second before it is returned.
func removeSettled(root *os.Root, path string, settle bool) error {
	delay := 10 * time.Millisecond
	for {
		err := root.RemoveAll(path)
		if err == nil || !settle || delay > 640*time.Millisecond || !shortFileLock(err) {
			return err
		}
		time.Sleep(delay)
		delay *= 2
	}
}

func shortFileLock(err error) bool {
	return errors.Is(err, windows.ERROR_SHARING_VIOLATION) || errors.Is(err, windows.ERROR_ACCESS_DENIED) ||
		errors.Is(err, windows.ERROR_DIR_NOT_EMPTY) || errors.Is(err, windows.ERROR_LOCK_VIOLATION)
}

func writeStaged(root *os.Root, path string, reader io.Reader) error {
	if err := root.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	f, err := root.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, reader)
	if err == nil {
		err = f.Sync()
	}
	return errors.Join(err, f.Close())
}

func unpackSetup(root *os.Root, stage, payload string) ([]string, setupPins, error) {
	var pins setupPins
	data, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		return nil, pins, err
	}
	archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, pins, err
	}
	var files []string
	seen := make(map[string]bool)
	for _, f := range archive.File {
		key := strings.ToLower(f.Name)
		if seen[key] || f.Name == "." {
			return nil, pins, errors.New("duplicate or invalid setup material")
		}
		seen[key] = true
		path, err := filepath.Localize(f.Name)
		if err != nil || !f.Mode().IsRegular() || f.UncompressedSize64 > 64<<20 {
			return nil, pins, errors.New("invalid setup material")
		}
		if f.Name == "setup.json" {
			b, e := f.Open()
			if e != nil {
				return nil, pins, e
			}
			raw, readErr := io.ReadAll(b)
			_ = b.Close()
			if readErr != nil {
				return nil, pins, readErr
			}
			err = json.Unmarshal(raw, &pins)
			if err != nil {
				return nil, pins, err
			}
			continue
		}
		switch f.Name {
		case "README.md", "LICENSE-APACHE", "LICENSE-MIT", "crude-icon.ico", "crude-icon.svg", "crude-icon.png":
		default:
			if !strings.HasPrefix(f.Name, "fonts/") && !strings.HasPrefix(f.Name, "licenses/") {
				return nil, pins, errors.New("unexpected setup material")
			}
		}
		r, err := f.Open()
		if err != nil {
			return nil, pins, err
		}
		err = writeStaged(root, filepath.Join(stage, "new", path), r)
		_ = r.Close()
		if err != nil {
			return nil, pins, err
		}
		files = append(files, path)
	}
	for _, required := range []string{"setup.json", "crude-icon.ico", "license-apache", "license-mit", "readme.md", "fonts/crudertl-regular.ttf", "fonts/crudertl-bold.ttf", "fonts/license-dejavu", "fonts/license-vazir-code"} {
		if !seen[required] {
			return nil, pins, fmt.Errorf("missing setup file: %s", required)
		}
	}
	if !pins.valid() {
		return nil, pins, errors.New("incomplete setup material")
	}
	return files, pins, nil
}

func (p setupPins) valid() bool {
	if _, err := windows.GUIDFromString(p.GUID); err != nil || p.ProfileFace == "" || p.ProfileSize <= 0 {
		return false
	}
	source, err := url.Parse(p.FontSource)
	if err != nil || source.Scheme != "https" || source.Host != "raw.githubusercontent.com" || source.User != nil {
		return false
	}
	validHash := func(s string) bool { b, e := hex.DecodeString(s); return e == nil && len(b) == 32 }
	if len(p.FontSHA256) != len(nerdFiles) || !validHash(p.GitSHA256) {
		return false
	}
	tag, ok := strings.CutPrefix(p.GitReleaseURL, "https://github.com/git-for-windows/git/releases/download/v")
	version := strings.Replace(tag, ".windows.", ".", 1)
	if !ok || tag == version || strings.Trim(version, "0123456789.") != "" || p.GitAsset != "PortableGit-"+version+"-64-bit.7z.exe" {
		return false
	}
	for _, name := range nerdFiles {
		if !validHash(p.FontSHA256[name]) {
			return false
		}
	}
	return true
}

func verifyProgram(path string) error {
	ctx, cancel := context.WithTimeout(context.Background(), updateVersionTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "--version")
	cmd.SysProcAttr = hiddenProcAttr()
	out, err := cmd.Output()
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(out)) != buildinfo.VersionString() {
		return errors.New("the installed program does not match this release")
	}
	return nil
}

func addUserPath(bin string) error {
	key, _, err := registry.CreateKey(registry.CURRENT_USER, `Environment`, registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer key.Close()
	return appendPath(key, bin)
}

func appendPath(key registry.Key, bin string) error {
	raw, kind, err := key.GetStringValue("Path")
	if errors.Is(err, registry.ErrNotExist) {
		kind = registry.SZ
	} else if err != nil {
		return err
	}
	for part := range strings.SplitSeq(raw, ";") {
		expanded, _ := registry.ExpandString(strings.Trim(strings.TrimSpace(part), `"`))
		if strings.EqualFold(filepath.Clean(expanded), filepath.Clean(bin)) {
			return nil
		}
	}
	updated := raw
	if raw != "" && !strings.HasSuffix(raw, ";") {
		updated += ";"
	}
	updated += bin
	current, currentKind, err := key.GetStringValue("Path")
	if errors.Is(err, registry.ErrNotExist) {
		currentKind = registry.SZ
	} else if err != nil {
		return err
	}
	if current != raw || kind != currentKind {
		return errors.New("your PATH changed. Run setup again")
	}
	if kind == registry.EXPAND_SZ {
		return key.SetExpandStringValue("Path", updated)
	}
	return key.SetStringValue("Path", updated)
}
