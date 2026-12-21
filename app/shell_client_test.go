package app

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"crude/internal/clientstate"
	"crude/internal/elevation"
	"crude/internal/testpdf"
	"crude/tui/imagepreview"
	"crude/tui/pdfdoc"
)

func TestShellSVGCompilerUsesPrivateCache(t *testing.T) {
	home := t.TempDir()
	dir := svgCacheDirectory(home)
	if elevation.Elevated() {
		if dir != "" {
			t.Fatal("elevated process used a disk cache")
		}
		return
	}
	if dir == "" || filepath.Dir(dir) != DataDir(home) {
		t.Fatalf("missing private cache: %q", dir)
	}
	if err := imagepreview.WarmSVG(t.Context(), dir); err != nil {
		t.Fatal(err)
	}
	if svgCacheDirectory(home) != dir {
		t.Fatal("the compiler's files failed the next launch's privacy checks")
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(dir, "other")); err == nil && svgCacheDirectory(home) != "" {
		t.Fatal("accepted linked cache content")
	}
}

func TestShellPDFReaderUsesPrivateCache(t *testing.T) {
	home := t.TempDir()
	dir := compiledCacheDirectory(home, "pdf-cache")
	if elevation.Elevated() {
		if dir != "" {
			t.Fatal("elevated process used a disk cache")
		}
		return
	}
	if dir == "" || filepath.Dir(dir) != DataDir(home) || dir == svgCacheDirectory(home) {
		t.Fatalf("missing private cache: %q", dir)
	}
	pdfdoc.SetCacheDir(dir)
	warm, cancel := context.WithCancel(t.Context())
	err := pdfdoc.Warm(warm)
	cancel()
	if err != nil {
		t.Fatal(err)
	}
	doc, err := pdfdoc.Open(t.Context(), bytes.NewReader(testpdf.Book(1).Bytes()), "")
	if err != nil {
		t.Fatal(err)
	}
	doc.Close()
	if compiledCacheDirectory(home, "pdf-cache") != dir {
		t.Fatal("the PDF reader's files failed the next launch's privacy checks")
	}
}

func TestShellClientProfileAuthorityAndReopen(t *testing.T) {
	home := t.TempDir()
	one, err := openShellDraftProfile(home, "one")
	if err != nil {
		t.Fatal(err)
	}
	if duplicate, err := openShellDraftProfile(home, "one"); !errors.Is(err, ErrClientProfileBusy) {
		if duplicate != nil {
			_ = duplicate.Close()
		}
		t.Fatalf("same live profile admission: %v", err)
	}
	two, err := openShellDraftProfile(home, "two")
	if err != nil {
		_ = one.Close()
		t.Fatal(err)
	}
	for _, profile := range []*shellDraftProfile{one, two} {
		id := profile.attachment.ClientID
		_, err := profile.store.Save(t.Context(), clientstate.Put{ClientID: id, Epoch: profile.attachment.Epoch, RequestID: "save", Key: clientstate.Key{ClientID: id, WorkspaceID: "same-workspace", SessionID: "same-session"}, Draft: clientstate.Draft{Text: id + " draft", Cursor: 2, RefIDs: []string{id + "-ref"}}})
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, profile := range []*shellDraftProfile{one, two} {
		id, epoch := profile.attachment.ClientID, profile.attachment.Epoch
		if err := profile.Close(); err != nil {
			t.Fatal(err)
		}
		reopened, err := openShellDraftProfile(home, id)
		if err != nil {
			t.Fatal(err)
		}
		if reopened.attachment.Epoch != epoch+1 {
			t.Fatalf("clean reopen epoch: %+v", reopened.attachment)
		}
		record, err := reopened.store.Load(id, reopened.attachment.Epoch, clientstate.Key{ClientID: id, WorkspaceID: "same-workspace", SessionID: "same-session"})
		if err != nil || record.Draft.Text != id+" draft" || record.Draft.Cursor != 2 || len(record.Draft.RefIDs) != 1 || record.Draft.RefIDs[0] != id+"-ref" {
			t.Fatalf("private persisted draft: %+v %v", record, err)
		}
		if err := reopened.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestShellClientProfileCrashLeftTakeoverFencesOldOwner(t *testing.T) {
	home := t.TempDir()
	old, err := openShellDraftProfile(home, "crash-left")
	if err != nil {
		t.Fatal(err)
	}
	id, epoch := old.attachment.ClientID, old.attachment.Epoch
	key := clientstate.Key{ClientID: id, WorkspaceID: "workspace", SessionID: "session"}
	if _, err := old.store.Save(t.Context(), clientstate.Put{ClientID: id, Epoch: epoch, RequestID: "before-crash", Key: key, Draft: clientstate.Draft{Text: "retained after crash"}}); err != nil {
		t.Fatal(err)
	}
	// Model process death: release the OS lock without releasing the durable
	// attachment. Keep the old store only to prove all old authority is fenced.
	if err := old.lock.Unlock(); err != nil {
		t.Fatal(err)
	}
	defer old.store.Close()
	next, err := openShellDraftProfile(home, id)
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close()
	if next.attachment.Epoch != epoch+1 {
		t.Fatalf("takeover epoch: %+v", next.attachment)
	}
	record, err := next.store.Load(id, next.attachment.Epoch, key)
	if err != nil || record.Draft.Text != "retained after crash" {
		t.Fatalf("takeover lost draft: %+v %v", record, err)
	}
	if _, err := old.store.Load(id, epoch, key); !errors.Is(err, clientstate.ErrStaleEpoch) {
		t.Fatalf("old reader retained authority: %v", err)
	}
	if _, err := old.store.Save(t.Context(), clientstate.Put{ClientID: id, Epoch: epoch, RequestID: "stale", Key: key, Draft: clientstate.Draft{Text: "overwrite"}}); !errors.Is(err, clientstate.ErrStaleEpoch) {
		t.Fatalf("old writer retained authority: %v", err)
	}
	if err := old.store.Release(t.Context(), id, epoch); !errors.Is(err, clientstate.ErrStaleEpoch) {
		t.Fatalf("old release retained authority: %v", err)
	}
	if duplicate, err := openShellDraftProfile(home, id); !errors.Is(err, ErrClientProfileBusy) {
		if duplicate != nil {
			_ = duplicate.Close()
		}
		t.Fatalf("takeover did not own OS lock: %v", err)
	}
}

func TestShellClientProfileInvalidNamesAndTmuxIdentity(t *testing.T) {
	home := t.TempDir()
	for _, name := range []string{"", " leading", "trailing ", "new\nline", "tab\tname", "nul\x00name", strings.Repeat("x", clientstate.MaxIDBytes+1)} {
		profile, err := openShellDraftProfile(home, name)
		if profile != nil {
			_ = profile.Close()
		}
		if !errors.Is(err, clientstate.ErrInvalid) {
			t.Fatalf("invalid name %q: %v", name, err)
		}
	}
	t.Setenv("TMUX", "/private/tmux,123,0")
	t.Setenv("TMUX_PANE", "%1")
	one, err := defaultClientProfile(false)
	if err != nil {
		t.Fatal(err)
	}
	again, err := defaultClientProfile(false)
	if err != nil || again != one {
		t.Fatalf("terminal identity unstable: %q %q %v", one, again, err)
	}
	t.Setenv("TMUX_PANE", "%2")
	two, err := defaultClientProfile(false)
	if err != nil || two == one {
		t.Fatalf("different panes share profile: %q %q %v", one, two, err)
	}
	t.Setenv("TMUX", "/private/other-tmux,123,0")
	other, err := defaultClientProfile(false)
	if err != nil || other == two {
		t.Fatalf("different tmux servers share profile: %q %q %v", two, other, err)
	}
}

func TestDesktopProfilesWithoutTerminalIdentity(t *testing.T) {
	for _, k := range []string{"TMUX_PANE", "TERM_SESSION_ID", "WT_SESSION", "SSH_TTY", "PATH"} {
		t.Setenv(k, "")
	}
	home, other := t.TempDir(), t.TempDir()
	path := CLIFlags{Path: "local file"}
	open := func(home string) *shellDraftProfile {
		t.Helper()
		p, err := openInvocationProfile(home, "", path)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	one := open(home)
	defer one.Close()
	two := open(home)
	first, second := one.attachment.ClientID, two.attachment.ClientID
	if first == second {
		t.Fatal("two windows shared a live draft profile")
	}
	if got, err := openInvocationProfile(home, first, path); !errors.Is(err, ErrClientProfileBusy) {
		if got != nil {
			_ = got.Close()
		}
		t.Fatalf("explicit profile was silently replaced: %v", err)
	}
	if err := two.Close(); err != nil {
		t.Fatal(err)
	}
	reopened := open(home)
	defer reopened.Close()
	if reopened.attachment.ClientID != second || reopened.attachment.Epoch != two.attachment.Epoch+1 {
		t.Fatal("closed desktop profile was not reused")
	}
	independent := open(other)
	defer independent.Close()
	if independent.attachment.ClientID != first || independent.attachment.Epoch != 1 {
		t.Fatal("a different data home inherited this user's profile lock or epoch")
	}
}
