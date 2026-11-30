package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"crude/core/coreprotocol"
	"crude/internal/buildinfo"
	"crude/internal/logger"
	"crude/types/setting"
)

// releaseServer serves one GitHub release and its files.
type releaseServer struct {
	*httptest.Server
	mu      sync.Mutex
	tag     string
	files   map[string][]byte
	failAPI bool
}

func newReleaseServer(t *testing.T, tag string) *releaseServer {
	t.Helper()
	s := &releaseServer{tag: tag, files: map[string][]byte{}}
	archive := []byte("release archive " + tag)
	sum := sha256.Sum256(archive)
	s.files[updateArchiveName(tag)] = archive
	s.files[updateInstallerName()] = []byte("installer " + tag)
	s.files["SHA256SUMS"] = []byte(hex.EncodeToString(sum[:]) + "  " + updateArchiveName(tag) + "\n")
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		if r.URL.Path == "/repos/"+updateRepository+"/releases/latest" {
			if s.failAPI {
				http.Error(w, "rate limited", http.StatusForbidden)
				return
			}
			var assets []map[string]string
			for name := range s.files {
				assets = append(assets, map[string]string{"name": name, "browser_download_url": s.URL + "/download/" + name})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"tag_name": s.tag, "assets": assets})
			return
		}
		if data, ok := s.files[strings.TrimPrefix(r.URL.Path, "/download/")]; ok {
			_, _ = w.Write(data)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(s.Close)
	return s
}

// testUpdater is an updater for a managed installation whose installer is
// replaced: it records the staged files and makes the program report the
// release it installed.
type testUpdater struct {
	*updater
	mu       sync.Mutex
	mode     string
	installs int
	version  string
	staged   []string
}

func newTestUpdater(t *testing.T, api, mode string) *testUpdater {
	t.Helper()
	home := t.TempDir()
	lg, err := logger.OpenProcessLog(filepath.Join(home, "core.log"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = lg.Close() })
	tu := &testUpdater{mode: mode}
	tu.updater = &updater{home: home, program: filepath.Join(home, "bin", "crude"), log: lg, api: api, requests: make(chan string, 4),
		readMode: func() string { tu.mu.Lock(); defer tu.mu.Unlock(); return tu.mode }}
	tu.status = coreprotocol.UpdateStatus{Mode: mode}
	tu.installRelease = func(_ context.Context, release updateRelease, stage string) error {
		entries, _ := os.ReadDir(stage)
		tu.mu.Lock()
		defer tu.mu.Unlock()
		tu.installs++
		tu.staged = nil
		for _, entry := range entries {
			tu.staged = append(tu.staged, entry.Name())
		}
		tu.version = release.Tag
		return nil
	}
	tu.updater.installed = func(context.Context) string { tu.mu.Lock(); defer tu.mu.Unlock(); return tu.version }
	return tu
}

func (tu *testUpdater) setMode(mode string) { tu.mu.Lock(); tu.mode = mode; tu.mu.Unlock() }

func (tu *testUpdater) installCount() int { tu.mu.Lock(); defer tu.mu.Unlock(); return tu.installs }

func (tu *testUpdater) assertNoStage(t *testing.T) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(DataDir(tu.home), "updates")); err == nil {
		t.Fatal("an update attempt left its download folder")
	}
}

func requireReleasePlatform(t *testing.T) {
	if updateArchiveName("v0.0.0") == "" {
		t.Skipf("Crude has no release for %s/%s", runtime.GOOS, runtime.GOARCH)
	}
}

// Automatic mode installs a newer release in the background and leaves
// nothing behind; Crude then shows that a restart uses it.
func TestUpdaterInstallsANewerReleaseAndLeavesNoFiles(t *testing.T) {
	requireReleasePlatform(t)
	server := newReleaseServer(t, "v99.1.0")
	u := newTestUpdater(t, server.URL, setting.UpdatesAutomatic)
	u.check(context.Background(), false)
	status := u.Status()
	if status.State != coreprotocol.UpdateReady || status.Latest != "v99.1.0" || status.CheckedAt.IsZero() || u.installCount() != 1 {
		t.Fatalf("status after an automatic check: %+v, installs %d", status, u.installCount())
	}
	want := []string{"SHA256SUMS", updateArchiveName("v99.1.0"), updateInstallerName()}
	if strings.Join(u.staged, " ") != strings.Join(sortedCopy(want), " ") {
		t.Fatalf("the installer saw %v, want %v", u.staged, sortedCopy(want))
	}
	u.assertNoStage(t)
	u.check(context.Background(), false)
	if u.installCount() != 1 || u.Status().State != coreprotocol.UpdateReady {
		t.Fatal("an installed release was installed again")
	}
}

func sortedCopy(values []string) []string {
	out := append([]string(nil), values...)
	for i := range out {
		for j := i + 1; j < len(out); j++ {
			if out[j] < out[i] {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	return out
}

// Ask first shows a newer release and installs it only on request. A
// switch to automatic installs the release that waits.
func TestUpdaterAsksFirstAndFollowsAModeChange(t *testing.T) {
	requireReleasePlatform(t)
	server := newReleaseServer(t, "v99.2.0")
	u := newTestUpdater(t, server.URL, setting.UpdatesNotify)
	u.check(context.Background(), false)
	if status := u.Status(); status.State != coreprotocol.UpdateAvailable || status.Latest != "v99.2.0" || u.installCount() != 0 {
		t.Fatalf("ask first installed or did not show the release: %+v", status)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go u.run(ctx)
	u.setMode(setting.UpdatesAutomatic)
	u.SettingsChanged()
	deadline := time.Now().Add(10 * time.Second)
	for u.Status().State != coreprotocol.UpdateReady {
		if time.Now().After(deadline) {
			t.Fatalf("a switch to automatic did not install the waiting release: %+v", u.Status())
		}
		time.Sleep(10 * time.Millisecond)
	}
	if u.Status().Mode != setting.UpdatesAutomatic || u.installCount() != 1 {
		t.Fatalf("status after the mode change: %+v", u.Status())
	}
}

// A damaged download is never installed, the user is told why, and the
// download folder is removed.
func TestUpdaterRefusesAnArchiveThatDoesNotMatchItsChecksum(t *testing.T) {
	requireReleasePlatform(t)
	server := newReleaseServer(t, "v99.3.0")
	server.files[updateArchiveName("v99.3.0")] = []byte("changed in transit")
	u := newTestUpdater(t, server.URL, setting.UpdatesAutomatic)
	u.check(context.Background(), false)
	status := u.Status()
	if status.State != coreprotocol.UpdateFailed || !strings.Contains(status.Message, "does not match SHA256SUMS") || u.installCount() != 0 {
		t.Fatalf("a damaged archive was not refused: %+v", status)
	}
	u.assertNoStage(t)
}

// A scheduled check that fails stays quiet and tries again later; a check
// that the user asked for says why it failed.
func TestUpdaterReportsOnlyAManualCheckFailure(t *testing.T) {
	requireReleasePlatform(t)
	server := newReleaseServer(t, "v99.4.0")
	server.failAPI = true
	u := newTestUpdater(t, server.URL, setting.UpdatesNotify)
	u.check(context.Background(), false)
	if status := u.Status(); status.State != coreprotocol.UpdateCurrent || status.Message != "" {
		t.Fatalf("a scheduled check failure was shown: %+v", status)
	}
	u.check(context.Background(), true)
	if status := u.Status(); status.State != coreprotocol.UpdateFailed || !strings.Contains(status.Message, "403") {
		t.Fatalf("a manual check failure was not shown: %+v", status)
	}
}

// A release that another Crude already installed is ready at once; nothing
// is downloaded again.
func TestUpdaterSeesAReleaseThatIsAlreadyInstalled(t *testing.T) {
	requireReleasePlatform(t)
	server := newReleaseServer(t, "v99.5.0")
	u := newTestUpdater(t, server.URL, setting.UpdatesAutomatic)
	u.version = "v99.5.0"
	u.check(context.Background(), false)
	if status := u.Status(); status.State != coreprotocol.UpdateReady || u.installCount() != 0 {
		t.Fatalf("status = %+v, installs %d", status, u.installCount())
	}
}

// A program that the installer did not install is never replaced; the user
// still learns that a new release exists.
func TestUpdaterLeavesAnUnmanagedProgramAlone(t *testing.T) {
	requireReleasePlatform(t)
	server := newReleaseServer(t, "v99.6.0")
	u := newTestUpdater(t, server.URL, setting.UpdatesAutomatic)
	u.unmanaged = updateUnmanagedReason(filepath.Join(t.TempDir(), "crude"))
	u.check(context.Background(), false)
	u.install(context.Background())
	status := u.Status()
	if status.State != coreprotocol.UpdateUnmanaged || !strings.HasPrefix(status.Message, "v99.6.0 is available.") || u.installCount() != 0 {
		t.Fatalf("status = %+v, installs %d", status, u.installCount())
	}
}

func TestUpdateVersionRules(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{{"v1.2.0", "v1.1.9", true}, {"v1.2.0", "v1.2.0", false}, {"v1.2.0-rc.1", "v1.2.0", false}, {"v0.1.0", "dev", true}, {"dev", "v1.0.0", false}} {
		if got := semverNewer(c.a, c.b); got != c.want {
			t.Errorf("semverNewer(%q, %q) = %v", c.a, c.b, got)
		}
	}
	if got := parseVersionOutput("crude v0.9.3 (abc123, 2026-11-30)\n"); got != "v0.9.3" {
		t.Errorf("parseVersionOutput = %q", got)
	}
	if got := parseVersionOutput("bash: crude: command not found"); got != "" {
		t.Errorf("parseVersionOutput accepted %q", got)
	}
}

// A window that an update restart reopens keeps its arguments and resumes
// its session; an older resume or handover is not passed on.
func TestRelaunchArgsResumeTheSession(t *testing.T) {
	got := relaunchArgs([]string{"--resume", "old", "-w", "/work", "--core-handover=abc", "--resume=x", "notes.md"}, "s-1", CLIFlags{})
	want := "--resume s-1 -w /work notes.md"
	if strings.Join(got, " ") != want {
		t.Fatalf("relaunchArgs = %q, want %q", strings.Join(got, " "), want)
	}
	if olderCoreWaitFor("work is running", false) != 0 || olderCoreWaitFor("the core is already closing", false) != olderCoreClosingWait ||
		olderCoreWaitFor("work is running", true) != olderCoreWait {
		t.Fatal("wrong wait for an older core")
	}
}

// Update leftovers go: the newest data backup stays two weeks, older ones
// go; core images of other builds go a day after their last use.
func TestPruneUpdateLeftovers(t *testing.T) {
	home := t.TempDir()
	now := time.Now()
	backups := filepath.Join(DataDir(home), "backups")
	for name, age := range map[string]time.Duration{
		"update-20261101T000000Z": 30 * 24 * time.Hour, "update-20261120T000000Z": 10 * 24 * time.Hour,
		"update-20261129T000000Z": 24 * time.Hour, "manual-keep": 60 * 24 * time.Hour,
	} {
		writeAged(t, filepath.Join(backups, name, "workspace.db"), "data", age)
		at := now.Add(-age)
		_ = os.Chtimes(filepath.Join(backups, name), at, at)
	}
	if count, size := pruneUpdateBackups(home, now); count != 2 || size != 8 {
		t.Fatalf("removed %d backups of %d bytes, want 2 of 8", count, size)
	}
	left, _ := os.ReadDir(backups)
	var names []string
	for _, entry := range left {
		names = append(names, entry.Name())
	}
	if strings.Join(names, " ") != "manual-keep update-20261129T000000Z" {
		t.Fatalf("left %v", names)
	}
	writeAged(t, filepath.Join(backups, "update-20261129T000000Z", "workspace.db"), "data", 15*24*time.Hour)
	_ = os.Chtimes(filepath.Join(backups, "update-20261129T000000Z"), now.Add(-15*24*time.Hour), now.Add(-15*24*time.Hour))
	if count, _ := pruneUpdateBackups(home, now); count != 1 {
		t.Fatal("the newest backup stayed beyond two weeks")
	}

	images := CoreImageDir(home)
	writeAged(t, filepath.Join(images, coreImagePrefix+"old"), "old", 48*time.Hour)
	writeAged(t, filepath.Join(images, coreImagePrefix+"recent"), "recent", time.Hour)
	writeAged(t, filepath.Join(images, "unrelated.txt"), "keep", 48*time.Hour)
	count, _ := pruneCoreImages(home)
	_, oldErr := os.Stat(filepath.Join(images, coreImagePrefix+"old"))
	_, recentErr := os.Stat(filepath.Join(images, coreImagePrefix+"recent"))
	_, otherErr := os.Stat(filepath.Join(images, "unrelated.txt"))
	if recentErr != nil || otherErr != nil {
		t.Fatal("a recent image or another file was removed")
	}
	if runtime.GOOS == "linux" || runtime.GOOS == "windows" {
		if count != 1 || oldErr == nil {
			t.Fatalf("an unused old image stayed: removed %d", count)
		}
	}
}

// Source builds are already at their checkout's revision. Even an explicit
// check cannot turn one into a release installation or contact the network.
func TestDevelopmentBuildNeverChecksForReleaseUpdates(t *testing.T) {
	if !buildinfo.Development() {
		t.Skip("the fixture requires a development build")
	}
	home := t.TempDir()
	log, err := logger.OpenProcessLog(filepath.Join(home, "core.log"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = log.Close() }()
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { requests++ }))
	defer server.Close()
	u := newUpdater(home, filepath.Join(home, "crude"), log, func() string { return setting.UpdatesAutomatic }, nil)
	u.api = server.URL
	u.check(context.Background(), false)
	u.check(context.Background(), true)
	u.install(context.Background())
	if requests != 0 || u.Status().State != coreprotocol.UpdateDevelopment {
		t.Fatalf("development build used release updates: requests=%d status=%+v", requests, u.Status())
	}
}

func TestUpdateRestartKeepsTheCurrentWorkspaceAndComposerProfile(t *testing.T) {
	args := relaunchArgs([]string{"--workspace", "/original", "--resume=old", "--client-profile=old-profile", "--model", "custom", "/old/file.md"}, "new-session", CLIFlags{Workspace: "/current", ClientProfile: "stable-profile", Path: "/old/file.md"})
	want := "--workspace /current --client-profile stable-profile --resume new-session --model custom"
	if got := strings.Join(args, " "); got != want {
		t.Fatalf("restart entry = %q, want %q", got, want)
	}
}

// Updating last-use metadata must not look like an image mutation to another
// concurrent starter's digest verification. No extra marker files are needed.
func TestCoreImageReuseDoesNotChangeItsModificationGeneration(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(t.TempDir(), "source.exe")
	content := []byte("verified immutable image")
	if err := os.WriteFile(path, content, 0700); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(content)
	digest := hex.EncodeToString(sum[:])
	image, err := stageCoreImage(home, path, digest)
	if err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(image)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stageCoreImage(home, path, digest); err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(image)
	if err != nil {
		t.Fatal(err)
	}
	if !before.ModTime().Equal(after.ModTime()) {
		t.Fatal("last-use tracking changed the immutable image generation")
	}
	if err := verifyCoreImage(image, digest); err != nil {
		t.Fatal(err)
	}
}

// A busy request queue can coalesce a settings notification. Decisions still
// read the saved mode, not the older copy retained for status rendering.
func TestUpdaterDecisionUsesSavedModeEvenWhenTheQueueIsFull(t *testing.T) {
	u := newTestUpdater(t, "http://unused.invalid", setting.UpdatesAutomatic)
	for range cap(u.requests) {
		u.requests <- "check"
	}
	u.setMode(setting.UpdatesOff)
	u.SettingsChanged()
	if got := u.updater.mode(); got != setting.UpdatesOff {
		t.Fatalf("update decision used stale mode %q after Off was saved", got)
	}
}
