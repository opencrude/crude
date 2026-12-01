package app

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"golang.org/x/mod/semver"

	"crude/core/coreprotocol"
	"crude/internal/buildinfo"
	"crude/internal/logger"
	"crude/internal/network"
	"crude/types/setting"
)

// The core keeps the installed Crude current. It asks GitHub for the newest
// release, downloads it into one staging folder, and runs that release's own
// installer, which checks the archive against SHA256SUMS and replaces the
// program in place. The running Crude keeps its version until it restarts.
// Nothing else is kept: the staging folder is removed after every attempt.
const (
	updateRepository      = "opencrude/crude"
	updateFirstCheck      = time.Minute
	updateEvery           = 6 * time.Hour
	updateAPITimeout      = 30 * time.Second
	updateDownloadTimeout = 15 * time.Minute
	updateInstallTimeout  = 20 * time.Minute
	updateVersionTimeout  = 30 * time.Second
	updateArchiveLimit    = 512 << 20
	updateFileLimit       = 4 << 20
	updateLogRotateAbove  = 1 << 20
)

// programEnv names the installed program that spawned a detached core. The
// core itself runs from a staged image, so it cannot find that program
// otherwise.
const programEnv = "CRUDE_PROGRAM"

// updateRelease is one published release and the files an update needs.
type updateRelease struct {
	Tag       string
	Archive   string
	Installer string
	Assets    map[string]string // name to download URL
}

// updateRequestKind identifies one kind of work the updater can perform.
type updateRequestKind uint8

const (
	updateCheck updateRequestKind = iota
	updateInstall
	updateSettings
)

type updateRequest struct {
	kind    updateRequestKind
	checkID uint64
}

type updater struct {
	home    string
	program string
	log     *logger.ProcessLog
	// readMode reads the saved update mode. Only the run goroutine calls
	// it; Status reads the copy in status.Mode.
	readMode func() string
	changed  func()
	// api is the GitHub API root; tests replace it.
	api string
	// installRelease runs the release's installer and installed asks the
	// installed program for its version. Tests replace both.
	installRelease func(ctx context.Context, release updateRelease, stage string) error
	installed      func(ctx context.Context) string
	// unmanaged explains why this core does not install updates.
	unmanaged string

	// Pending kinds are ordered by first request. Repeated requests of one
	// kind coalesce, but never displace a different user action.
	requestsMu   sync.Mutex
	requests     []updateRequest
	requestsWake chan struct{}
	checkIssued  uint64
	mu           sync.Mutex
	status       coreprotocol.UpdateStatus
	release      *updateRelease
}

func newUpdater(home, program, coreGeneration string, log *logger.ProcessLog, readMode func() string, changed func()) *updater {
	u := &updater{home: home, program: program, log: log, readMode: readMode, changed: changed,
		api: "https://api.github.com", requestsWake: make(chan struct{}, 1)}
	u.installRelease, u.installed = u.runInstaller, u.installedVersion
	u.status = coreprotocol.UpdateStatus{Current: buildinfo.Version, Program: program, Mode: readMode(), CheckEpoch: updateCheckEpoch(coreGeneration)}
	u.unmanaged = updateUnmanagedReason(program)
	if buildinfo.Development() {
		u.status.State = coreprotocol.UpdateDevelopment
	} else if u.unmanaged != "" {
		u.status.State, u.status.Message = coreprotocol.UpdateUnmanaged, u.unmanaged
	}
	return u
}

// updateCheckEpoch exposes a domain-separated fingerprint, not the private
// core owner token. It changes when a new core owns the update worker.
func updateCheckEpoch(coreGeneration string) string {
	if coreGeneration == "" {
		return ""
	}
	sum := sha256.Sum256([]byte("crude-update-check-v1\x00" + coreGeneration))
	return hex.EncodeToString(sum[:16])
}

// updateUnmanagedReason says why Crude must not replace program, or "".
func updateUnmanagedReason(program string) string {
	if buildinfo.Development() {
		return "This is a development build. Build Crude again or install a release to update it."
	}
	if updateArchiveName("v0.0.0") == "" {
		return "Crude has no release for this system, so it cannot update itself here."
	}
	if program == "" || !filepath.IsAbs(program) {
		return "Crude cannot find its installed program, so it cannot update itself. Run the installer to update."
	}
	// Both installers keep a file beside the program they manage: the
	// Linux installer its notices folder, the Windows installer its lock.
	marker := ".crude-licenses"
	if runtime.GOOS == "windows" {
		marker = ".crude-install.lock"
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(program), marker)); err != nil {
		return "This Crude was not installed by the Crude installer, so it does not replace itself. Update it the way you installed it."
	}
	return ""
}

func updateArchiveName(tag string) string {
	switch runtime.GOOS + "/" + runtime.GOARCH {
	case "linux/amd64":
		return "crude_" + tag + "_linux_amd64.tar.gz"
	case "windows/amd64":
		return "crude_" + tag + "_windows_amd64.zip"
	}
	return ""
}

func updateInstallerName() string {
	if runtime.GOOS == "windows" {
		return "install.ps1"
	}
	return "install.sh"
}

// Status implements core.UpdateService.
func (u *updater) Status() coreprotocol.UpdateStatus {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.status
}

// mode reads the saved authority before making a worker decision. Status
// keeps a rendering copy, never a second authority for installation policy.
func (u *updater) mode() string {
	mode := u.readMode()
	u.set(func(s *coreprotocol.UpdateStatus) { s.Mode = mode })
	return mode
}

// Check implements core.UpdateService.
func (u *updater) Check() uint64 {
	if u.Status().CheckEpoch == "" {
		return 0
	}
	return u.request(updateCheck)
}

// Install implements core.UpdateService.
func (u *updater) Install() { u.request(updateInstall) }

// SettingsChanged lets a new update mode take effect at once.
func (u *updater) SettingsChanged() { u.request(updateSettings) }

// request retains one pending request of each kind. Its bounded wake signal
// carries no work itself, so a busy worker cannot silently lose an action.
func (u *updater) request(kind updateRequestKind) uint64 {
	u.requestsMu.Lock()
	defer u.requestsMu.Unlock()
	for _, pending := range u.requests {
		if pending.kind == kind {
			return pending.checkID
		}
	}
	request := updateRequest{kind: kind}
	if kind == updateCheck {
		u.checkIssued++
		request.checkID = u.checkIssued
	}
	u.requests = append(u.requests, request)
	u.wakeRequests()
	return request.checkID
}

// nextRequest preserves the order of distinct actions. Re-arm the signal
// while holding the same lock so remaining work cannot miss its wakeup.
func (u *updater) nextRequest() (updateRequest, bool) {
	u.requestsMu.Lock()
	defer u.requestsMu.Unlock()
	if len(u.requests) == 0 {
		return updateRequest{}, false
	}
	kind := u.requests[0]
	copy(u.requests, u.requests[1:])
	u.requests = u.requests[:len(u.requests)-1]
	if len(u.requests) > 0 {
		u.wakeRequests()
	}
	return kind, true
}

func (u *updater) wakeRequests() {
	select {
	case u.requestsWake <- struct{}{}:
	default:
	}
}

func (u *updater) set(change func(*coreprotocol.UpdateStatus)) {
	u.mu.Lock()
	before := u.status
	change(&u.status)
	same := before == u.status
	u.mu.Unlock()
	if !same && u.changed != nil {
		u.changed()
	}
}

func (u *updater) logf(level, msg string, pairs ...any) {
	if level == "INFO" {
		u.log.Info("UPDATE", msg, pairs...)
	} else {
		u.log.Warn("UPDATE", msg, pairs...)
	}
}

// run serves checks and installations until ctx ends. One goroutine does
// all the work, so two installations never overlap in this core.
func (u *updater) run(ctx context.Context) {
	timer := time.NewTimer(updateFirstCheck)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			if u.unmanaged == "" && u.mode() != setting.UpdatesOff {
				u.check(ctx, false, 0)
			}
			timer.Reset(updateEvery)
		case <-u.requestsWake:
			kind, ok := u.nextRequest()
			if !ok {
				continue
			}
			switch kind.kind {
			case updateCheck:
				u.check(ctx, true, kind.checkID)
			case updateInstall:
				u.install(ctx)
			case updateSettings:
				mode := u.readMode()
				u.set(func(s *coreprotocol.UpdateStatus) { s.Mode = mode })
				if mode == setting.UpdatesAutomatic && u.Status().State == coreprotocol.UpdateAvailable {
					u.install(ctx)
				}
			}
		}
	}
}

// check looks for a newer release. A manual check shows its progress and
// its failure; a scheduled one only logs a failure and tries again later.
func (u *updater) check(ctx context.Context, manual bool, checkID uint64) {
	if u.Status().State == coreprotocol.UpdateDevelopment {
		if checkID != 0 {
			u.set(func(s *coreprotocol.UpdateStatus) { s.CheckSequence = checkID })
		}
		return
	}
	before := u.Status()
	u.set(func(s *coreprotocol.UpdateStatus) { s.Checking, s.CheckError = true, "" })
	defer u.set(func(s *coreprotocol.UpdateStatus) {
		s.Checking = false
		if checkID != 0 {
			s.CheckSequence = checkID
		}
	})
	if manual {
		u.set(func(s *coreprotocol.UpdateStatus) {
			if s.State != coreprotocol.UpdateReady && s.State != coreprotocol.UpdateUnmanaged {
				s.State, s.Message = coreprotocol.UpdateChecking, ""
			}
		})
	}
	release, err := u.latest(ctx)
	if err != nil {
		u.logf("WARN", "check_failed", "manual", manual, "error", err.Error())
		u.set(func(s *coreprotocol.UpdateStatus) {
			s.CheckError = "Crude could not check for updates: " + userError(err)
			if s.State == coreprotocol.UpdateChecking {
				s.State = before.State
			}
			if manual && s.State != coreprotocol.UpdateReady && s.State != coreprotocol.UpdateUnmanaged {
				s.State, s.Message = coreprotocol.UpdateFailed, "Crude could not check for updates: "+userError(err)
			}
		})
		return
	}
	now := time.Now()
	installed := u.installed(ctx)
	newer := semverNewer(release.Tag, buildinfo.Version)
	u.logf("INFO", "checked", "manual", manual, "latest", release.Tag, "current", buildinfo.Version, "installed", installed)
	if u.unmanaged != "" {
		u.set(func(s *coreprotocol.UpdateStatus) {
			s.CheckedAt, s.Latest, s.State = now, release.Tag, coreprotocol.UpdateUnmanaged
			s.Message = u.unmanaged
			if newer {
				s.Message = release.Tag + " is available. " + u.unmanaged
			}
		})
		return
	}
	switch {
	case semverNewer(installed, buildinfo.Version) && !semverNewer(release.Tag, installed):
		// Another core or the installer already installed the newest release.
		u.set(func(s *coreprotocol.UpdateStatus) {
			s.CheckedAt, s.Latest, s.State, s.Message = now, installed, coreprotocol.UpdateReady, ""
		})
	case !newer:
		u.set(func(s *coreprotocol.UpdateStatus) {
			s.CheckedAt, s.Latest, s.State, s.Message = now, release.Tag, coreprotocol.UpdateCurrent, ""
		})
	default:
		u.mu.Lock()
		u.release = &release
		u.mu.Unlock()
		u.set(func(s *coreprotocol.UpdateStatus) {
			s.CheckedAt, s.Latest, s.State, s.Message = now, release.Tag, coreprotocol.UpdateAvailable, ""
		})
		mode := u.readMode()
		u.set(func(s *coreprotocol.UpdateStatus) { s.Mode = mode })
		if mode == setting.UpdatesAutomatic {
			u.install(ctx)
		}
	}
}

// install downloads and installs the newer release found by the last check.
func (u *updater) install(ctx context.Context) {
	u.mu.Lock()
	release := u.release
	u.mu.Unlock()
	if u.unmanaged != "" || release == nil || u.Status().State == coreprotocol.UpdateReady {
		return
	}
	started := time.Now()
	u.logf("INFO", "install_start", "version", release.Tag, "program", u.program)
	u.set(func(s *coreprotocol.UpdateStatus) { s.State, s.Message = coreprotocol.UpdateDownloading, "" })
	stage := filepath.Join(DataDir(u.home), "updates")
	_ = os.RemoveAll(stage)
	defer func() { _ = os.RemoveAll(stage) }()
	err := u.download(ctx, *release, stage)
	if err == nil {
		u.set(func(s *coreprotocol.UpdateStatus) { s.State = coreprotocol.UpdateInstalling })
		err = u.installRelease(ctx, *release, stage)
	}
	if err == nil {
		if installed := u.installed(ctx); installed != release.Tag {
			err = fmt.Errorf("the installer finished, but the program reports version %q", installed)
		}
	}
	if err != nil {
		u.logf("WARN", "install_failed", "version", release.Tag, "elapsed", time.Since(started).Round(time.Second), "error", err.Error())
		u.set(func(s *coreprotocol.UpdateStatus) {
			s.State = coreprotocol.UpdateFailed
			s.Message = "Crude could not install " + release.Tag + ": " + userError(err)
		})
		return
	}
	u.logf("INFO", "installed", "version", release.Tag, "elapsed", time.Since(started).Round(time.Second))
	u.set(func(s *coreprotocol.UpdateStatus) { s.State, s.Message = coreprotocol.UpdateReady, "" })
}

// latest asks GitHub for the newest release this build should follow: a
// prerelease build follows prereleases, a release build only releases.
func (u *updater) latest(ctx context.Context) (updateRelease, error) {
	ctx, cancel := context.WithTimeout(ctx, updateAPITimeout)
	defer cancel()
	type asset struct {
		Name string `json:"name"`
		URL  string `json:"browser_download_url"`
	}
	type release struct {
		Tag        string  `json:"tag_name"`
		Draft      bool    `json:"draft"`
		Prerelease bool    `json:"prerelease"`
		Assets     []asset `json:"assets"`
	}
	prerelease := semver.Prerelease(buildinfo.Version) != ""
	url := u.api + "/repos/" + updateRepository + "/releases/latest"
	if prerelease {
		url = u.api + "/repos/" + updateRepository + "/releases?per_page=30"
	}
	body, err := u.get(ctx, url, updateFileLimit)
	if err != nil {
		return updateRelease{}, err
	}
	var candidates []release
	if prerelease {
		err = json.Unmarshal(body, &candidates)
	} else {
		var one release
		err = json.Unmarshal(body, &one)
		candidates = []release{one}
	}
	if err != nil {
		return updateRelease{}, fmt.Errorf("the release list is not valid: %w", err)
	}
	var best *release
	for i := range candidates {
		c := &candidates[i]
		if c.Draft || !semver.IsValid(c.Tag) || (c.Prerelease && !prerelease) {
			continue
		}
		if best == nil || semver.Compare(c.Tag, best.Tag) > 0 {
			best = c
		}
	}
	if best == nil {
		return updateRelease{}, errors.New("no published release was found")
	}
	out := updateRelease{Tag: best.Tag, Archive: updateArchiveName(best.Tag), Installer: updateInstallerName(), Assets: map[string]string{}}
	for _, a := range best.Assets {
		out.Assets[a.Name] = a.URL
	}
	return out, nil
}

func (u *updater) open(ctx context.Context, url string) (io.ReadCloser, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Accept", "application/vnd.github+json")
	request.Header.Set("User-Agent", "crude/"+buildinfo.Version)
	response, err := network.NewClient(0).Do(request)
	if err != nil {
		return nil, err
	}
	if response.StatusCode != http.StatusOK {
		_ = response.Body.Close()
		return nil, fmt.Errorf("GitHub answered %s", response.Status)
	}
	return response.Body, nil
}

func (u *updater) get(ctx context.Context, url string, limit int64) ([]byte, error) {
	body, err := u.open(ctx, url)
	if err != nil {
		return nil, err
	}
	defer func() { _ = body.Close() }()
	data, err := io.ReadAll(io.LimitReader(body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%s is larger than %d bytes", url, limit)
	}
	return data, nil
}

// fetch saves url as path and returns the SHA-256 of what it saved. It
// streams to disk, so the core never holds a release archive in memory.
func (u *updater) fetch(ctx context.Context, url, path string, limit int64) (string, error) {
	body, err := u.open(ctx, url)
	if err != nil {
		return "", err
	}
	defer func() { _ = body.Close() }()
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", err
	}
	hash := sha256.New()
	n, err := io.Copy(io.MultiWriter(file, hash), io.LimitReader(body, limit+1))
	err = errors.Join(err, file.Close())
	if err == nil && n > limit {
		err = fmt.Errorf("%s is larger than %d bytes", url, limit)
	}
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

// download saves the release archive, its checksums and its installer in
// stage and checks the archive against SHA256SUMS.
func (u *updater) download(ctx context.Context, release updateRelease, stage string) error {
	ctx, cancel := context.WithTimeout(ctx, updateDownloadTimeout)
	defer cancel()
	if err := os.MkdirAll(stage, 0o700); err != nil {
		return err
	}
	archiveSum := ""
	for _, name := range []string{"SHA256SUMS", release.Installer, release.Archive} {
		url := release.Assets[name]
		if url == "" {
			return fmt.Errorf("release %s has no file %s", release.Tag, name)
		}
		limit := int64(updateFileLimit)
		if name == release.Archive {
			limit = updateArchiveLimit
		}
		sum, err := u.fetch(ctx, url, filepath.Join(stage, name), limit)
		if err != nil {
			return fmt.Errorf("download %s: %w", name, err)
		}
		if name == release.Archive {
			archiveSum = sum
		}
	}
	sums, err := os.ReadFile(filepath.Join(stage, "SHA256SUMS"))
	if err != nil {
		return err
	}
	expected := ""
	for _, line := range strings.Split(string(sums), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 && strings.TrimPrefix(fields[1], "*") == release.Archive {
			if expected != "" {
				return errors.New("SHA256SUMS lists the archive twice")
			}
			expected = strings.ToLower(fields[0])
		}
	}
	if expected == "" || archiveSum != expected {
		return errors.New("the downloaded archive does not match SHA256SUMS")
	}
	return nil
}

// runInstaller runs the release's installer without questions. It keeps
// the running Crude open and leaves PATH and shell files alone; a desktop
// window that is installed is updated with the program.
func (u *updater) runInstaller(ctx context.Context, release updateRelease, stage string) error {
	ctx, cancel := context.WithTimeout(ctx, updateInstallTimeout)
	defer cancel()
	installer := filepath.Join(stage, release.Installer)
	dir := filepath.Dir(u.program)
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		shell := filepath.Join(os.Getenv("SystemRoot"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
		if _, err := os.Stat(shell); err != nil {
			shell = "powershell.exe"
		}
		cmd = exec.CommandContext(ctx, shell, "-NoLogo", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass",
			"-File", installer, "-Yes", "-NoStop", "-NoPath", "-Version", release.Tag, "-From", stage, "-InstallDir", dir)
	} else {
		cmd = exec.CommandContext(ctx, "bash", installer, "--yes", "--no-stop", "--no-path",
			"--version", release.Tag, "--from", stage, "--install-dir", dir)
	}
	cmd.Dir = stage
	cmd.SysProcAttr = hiddenProcAttr()
	cmd.WaitDelay = 5 * time.Second
	path := filepath.Join(LogDir(u.home), "update.log")
	_ = os.MkdirAll(filepath.Dir(path), 0o700)
	_ = logger.RotateProcessLog(path, updateLogRotateAbove)
	logFile, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = logFile.Close() }()
	_, _ = fmt.Fprintf(logFile, "%s install %s into %s\n", time.Now().Format(time.RFC3339), release.Tag, dir)
	var tail bytes.Buffer
	output := io.MultiWriter(logFile, &lastLines{buf: &tail})
	cmd.Stdout, cmd.Stderr = output, output
	err = cmd.Run()
	_, _ = fmt.Fprintf(logFile, "%s installer finished: %v\n", time.Now().Format(time.RFC3339), err)
	if err != nil {
		if line := lastLine(tail.String()); line != "" {
			return fmt.Errorf("%s (%w). The installer's output is in %s", line, err, path)
		}
		return fmt.Errorf("the installer failed (%w). Its output is in %s", err, path)
	}
	return nil
}

// installedVersion asks the installed program for its version.
func (u *updater) installedVersion(ctx context.Context) string {
	if u.program == "" {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, updateVersionTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, u.program, "--version")
	cmd.SysProcAttr = hiddenProcAttr()
	out, err := cmd.Output()
	if err != nil {
		u.logf("WARN", "installed_version_failed", "program", u.program, "error", err.Error())
		return ""
	}
	version := parseVersionOutput(string(out))
	if version == "" {
		u.logf("WARN", "installed_version_invalid", "program", u.program)
	}
	return version
}

// parseVersionOutput reads "crude v0.9.3 (...)".
func parseVersionOutput(out string) string {
	fields := strings.Fields(out)
	if len(fields) >= 2 && fields[0] == "crude" && semver.IsValid(fields[1]) {
		return fields[1]
	}
	return ""
}

// semverNewer reports whether a is a valid version newer than b. A
// development build is older than every release.
func semverNewer(a, b string) bool {
	if !semver.IsValid(a) {
		return false
	}
	if !semver.IsValid(b) {
		return true
	}
	return semver.Compare(a, b) > 0
}

// userError keeps an error short enough for one status line.
func userError(err error) string {
	text := strings.TrimSpace(err.Error())
	if len(text) > 240 {
		text = text[:240] + "…"
	}
	return text
}

// lastLines keeps the last 4 KiB of the installer's output.
type lastLines struct{ buf *bytes.Buffer }

func (l *lastLines) Write(p []byte) (int, error) {
	l.buf.Write(p)
	if l.buf.Len() > 4<<10 {
		next := append([]byte(nil), l.buf.Bytes()[l.buf.Len()-4<<10:]...)
		l.buf.Reset()
		l.buf.Write(next)
	}
	return len(p), nil
}

func lastLine(text string) string {
	var last string
	scanner := bufio.NewScanner(strings.NewReader(text))
	for scanner.Scan() {
		if line := strings.TrimSpace(scanner.Text()); line != "" {
			last = line
		}
	}
	return last
}

// coreProgram is the installed program this core updates: the program that
// spawned it, or its own file when it was started directly. A staged core
// image is never an installation.
func coreProgram(home string) string {
	program := os.Getenv(programEnv)
	if program == "" {
		program, _ = os.Executable()
	}
	if program == "" || filepath.Dir(program) == CoreImageDir(home) {
		return ""
	}
	return program
}
