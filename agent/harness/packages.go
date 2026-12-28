package harness

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"crude/internal/network"
	"crude/workspace/commandrun"
)

const (
	// packageMarker is written last in the folder of an installed package. A
	// folder without it is an install that did not end, and is never used.
	packageMarker = ".crude-package"
	// unfinishedInstall is the age at which a folder without a marker is
	// certainly not an install that still runs.
	unfinishedInstall = 24 * time.Hour
	// keptInstalls is how many versions of an agent stay on disk. A program
	// that runs from the version before still reads its files.
	keptInstalls = 2
)

// packageRecord is the content of a package marker.
type packageRecord struct {
	Launcher string `json:"launcher"`
	Package  string `json:"package"`
	// Program is the agent program, relative to the folder.
	Program string    `json:"program"`
	At      time.Time `json:"at"`
}

// installedPackage is an agent package in Crude's own agent folder.
type installedPackage struct {
	dir     string
	record  packageRecord
	program string
}

// packages returns the installed packages of an agent, newest first.
func (in *Installer) packages(agent Agent, launcher Launcher) []installedPackage {
	if in.Dir == "" {
		return nil
	}
	root := filepath.Join(in.Dir, agent.ID)
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	var found []installedPackage
	for _, entry := range entries {
		dir := filepath.Join(root, entry.Name())
		data, err := os.ReadFile(filepath.Join(dir, packageMarker))
		if err != nil {
			continue
		}
		var record packageRecord
		if json.Unmarshal(data, &record) != nil || record.Launcher != launcher.ID || !filepath.IsLocal(record.Program) {
			continue
		}
		program := filepath.Join(dir, record.Program)
		if info, err := os.Stat(program); err != nil || info.IsDir() {
			continue
		}
		found = append(found, installedPackage{dir: dir, record: record, program: program})
	}
	slices.SortFunc(found, func(a, b installedPackage) int { return b.record.At.Compare(a.record.At) })
	return found
}

// packageProgram returns the program of an agent package and installs the
// package when Crude has no version of it. An older version runs at once,
// while Crude installs the new one for the next start.
func (in *Installer) packageProgram(ctx context.Context, agent Agent, launcher Launcher, target PackageTarget, manager string, report func(string)) (string, error) {
	installed := in.packages(agent, launcher)
	for _, item := range installed {
		if item.record.Package == target.Package {
			return item.program, nil
		}
	}
	if len(installed) > 0 {
		in.updates.Go(func() { _, _ = in.installPackage(ctx, agent, launcher, target, manager) })
		return installed[0].program, nil
	}
	if report != nil {
		report(installingText(agent))
	}
	return in.installPackage(ctx, agent, launcher, target, manager)
}

func installingText(agent Agent) string {
	return fmt.Sprintf("Crude installs %s %s. This can take some minutes the first time.", agent.Name, agent.Version)
}

// installPackage installs an agent package in a folder of its own. The agent
// starts from that folder, so an install that was stopped half way never
// breaks a later start.
func (in *Installer) installPackage(ctx context.Context, agent Agent, launcher Launcher, target PackageTarget, manager string) (string, error) {
	if in.Dir == "" {
		return "", errors.New("no folder for installed agents is set")
	}
	root := filepath.Join(in.Dir, agent.ID)
	unlock := in.lock(root)
	defer unlock()
	for _, item := range in.packages(agent, launcher) {
		if item.record.Package == target.Package {
			return item.program, nil
		}
	}
	suffix := make([]byte, 4)
	if _, err := rand.Read(suffix); err != nil {
		return "", err
	}
	dir := filepath.Join(root, versionName(agent)+"-"+hex.EncodeToString(suffix))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	done := false
	defer func() {
		if !done {
			_ = os.RemoveAll(dir)
		}
	}()
	expand := func(text string) string {
		return strings.NewReplacer("{dir}", dir, "{package}", target.Package).Replace(text)
	}
	arguments := make([]string, len(launcher.Install))
	for i, argument := range launcher.Install {
		arguments[i] = expand(argument)
	}
	environment := network.RouteOf(ctx).Environ()
	for name, value := range launcher.Env {
		environment = append(environment, name+"="+filepath.FromSlash(expand(value)))
	}
	result, err := commandrun.RunOwnedCommand(ctx, commandrun.OwnedCommand{
		Executable: manager, Arguments: arguments, Directory: dir, Environment: environment, OutputLimit: 1 << 20,
	})
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if detail := lastLines(string(result.Output), 6); detail != "" {
			return "", fmt.Errorf("install %s: %s", agent.Name, detail)
		}
		return "", fmt.Errorf("install %s: %w", agent.Name, err)
	}
	program, err := launcher.program(dir, agent.ID, target.Package)
	if err != nil {
		return "", fmt.Errorf("install %s: %w", agent.Name, err)
	}
	record, err := json.Marshal(packageRecord{Launcher: launcher.ID, Package: target.Package, Program: program, At: time.Now().UTC()})
	if err != nil {
		return "", err
	}
	if err := writeFileAtomic(filepath.Join(dir, packageMarker), record, 0o644); err != nil {
		return "", err
	}
	done = true
	in.removeOldPackages(agent, launcher)
	return filepath.Join(dir, program), nil
}

// removeOldPackages removes the versions that nothing uses any more and the
// installs that never ended.
func (in *Installer) removeOldPackages(agent Agent, launcher Launcher) {
	installed := in.packages(agent, launcher)
	for _, item := range installed[min(keptInstalls, len(installed)):] {
		_ = os.RemoveAll(item.dir)
	}
	root := filepath.Join(in.Dir, agent.ID)
	entries, _ := os.ReadDir(root)
	for _, entry := range entries {
		dir := filepath.Join(root, entry.Name())
		if !entry.IsDir() || fileExists(filepath.Join(dir, packageMarker)) || fileExists(filepath.Join(dir, installedMarker)) {
			continue
		}
		if info, err := entry.Info(); err == nil && time.Since(info.ModTime()) > unfinishedInstall {
			_ = os.RemoveAll(dir)
		}
	}
}

func fileExists(name string) bool {
	_, err := os.Stat(name)
	return err == nil
}

// program finds the agent program of a package in its install folder,
// relative to that folder: the program with the name of the package or of the
// agent. A package can give one program several names; then any of them does.
func (l Launcher) program(dir, agent, pkg string) (string, error) {
	return l.programFor(runtime.GOOS, dir, agent, pkg)
}

func (l Launcher) programFor(goos, dir, agent, pkg string) (string, error) {
	folder := l.Bin
	if goos == "windows" {
		folder = l.BinWindows
	}
	entries, err := os.ReadDir(filepath.Join(dir, filepath.FromSlash(folder)))
	if err != nil {
		return "", err
	}
	names := map[string]string{}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name, extension := entry.Name(), strings.ToLower(filepath.Ext(entry.Name()))
		if goos == "windows" {
			// A program folder on Windows also holds scripts for other
			// shells, which Windows cannot start.
			if extension != ".cmd" && extension != ".exe" && extension != ".bat" {
				continue
			}
			name = strings.TrimSuffix(entry.Name(), filepath.Ext(entry.Name()))
			if names[name] != "" && extension != ".exe" {
				continue
			}
		}
		names[name] = entry.Name()
	}
	for _, name := range []string{packageName(pkg), agent} {
		if file := names[name]; file != "" {
			return filepath.Join(filepath.FromSlash(folder), file), nil
		}
	}
	var first string
	var content []byte
	for _, name := range slices.Sorted(maps.Keys(names)) {
		file := filepath.Join(filepath.FromSlash(folder), names[name])
		data, err := os.ReadFile(filepath.Join(dir, file))
		if err != nil {
			return "", err
		}
		if first != "" && !bytes.Equal(data, content) {
			return "", fmt.Errorf("the package %s has more than one program: %s", pkg, strings.Join(slices.Sorted(maps.Keys(names)), ", "))
		}
		if first == "" {
			first, content = file, data
		}
	}
	if first == "" {
		return "", fmt.Errorf("the package %s has no program", pkg)
	}
	return first, nil
}

// packageName is the name of a package without its scope and version, for
// example "gemini-cli" for "@google/gemini-cli@1.2.3" and "agent" for
// "agent==1.2".
func packageName(pkg string) string {
	if i := strings.LastIndex(pkg, "/"); i >= 0 {
		pkg = pkg[i+1:]
	}
	name, _, _ := strings.Cut(pkg, "@")
	name, _, _ = strings.Cut(name, "=")
	return name
}
