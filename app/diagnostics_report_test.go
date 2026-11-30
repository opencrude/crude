package app

import (
	"archive/zip"
	"context"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"crude/internal/perfdata"
)

func writeAged(t *testing.T, path, text string, age time.Duration) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	at := time.Now().Add(-age)
	if err := os.Chtimes(path, at, at); err != nil {
		t.Fatal(err)
	}
}

// A tester sends one file without knowing where Crude keeps its files. The
// report holds the logs that explain a failure, the recent crash reports and
// session logs, and the settings without one secret. It never starts a core.
func TestDiagnosticsReportCollectsEvidenceWithoutSecrets(t *testing.T) {
	home := t.TempDir()
	logs, data := LogDir(home), DataDir(home)
	writeAged(t, filepath.Join(logs, "core.log"), strings.Repeat("x", reportLogTail)+"\nCORE_TAIL settings_queued\n", 0)
	writeAged(t, filepath.Join(logs, "window.log"), "window start\nerror: FontconfigNoMatch\n", time.Minute)
	writeAged(t, filepath.Join(logs, "update.log"), "installed v1.2.3\n", time.Minute)
	for i := range reportShellLogs + 2 {
		writeAged(t, filepath.Join(logs, "shell-"+string(rune('a'+i))+".log"), "shell "+string(rune('a'+i)), time.Duration(i+1)*time.Hour)
	}
	writeAged(t, filepath.Join(data, "crashes", "tui-new.log"), "Crude tui crash report\n\nPanic at now: CRASH_TEXT", time.Hour)
	writeAged(t, filepath.Join(data, "crashes", "core-old.log"), "Crude core crash report\n\nold", 40*24*time.Hour)
	for i, name := range []string{"s1", "s2", "s3", "s4"} {
		writeAged(t, filepath.Join(data, "workspaces", "w"+name, "sessions", name, "session.log"), "SESSION "+name, time.Duration(i+1)*time.Hour)
	}
	writeAged(t, configPathIn(home), `{"accounts":[{"name":"Custom","api_key":"sk-SECRET","base_url":"https://user:PASSWORD@example.test/v1?auth=QUERY-SECRET#fragment",
		"headers":{"X-Extra":"HEADER-SECRET"},"model":"m1","env":{"ACCESS":"ENV-SECRET"},"args":["--credential=ARG-SECRET"]}],"theme":{"preset":"dark"},"updates":{"mode":"notify"}}`, 0)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	path, err := WriteDiagnosticsReport(ctx, home, nil)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(path) != perfdata.ReportsDir(home) || !strings.HasPrefix(filepath.Base(path), "crude-diagnostics-") {
		t.Fatalf("report saved at %s", path)
	}
	if info, err := os.Stat(path); err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("report is not a private file: %v %v", info, err)
	}
	archive, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = archive.Close() }()
	files := map[string]string{}
	for _, file := range archive.File {
		r, err := file.Open()
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(r)
		_ = r.Close()
		files[file.Name] = string(body)
	}
	for _, name := range []string{"summary.txt", "README.txt", "logs/core.log", "logs/window.log", "logs/update.log",
		"logs/shell-a.log", "logs/shell-e.log", "crashes/tui-new.log", "sessions/ws1/s1.log", "sessions/ws3/s3.log", "settings-redacted.json"} {
		if _, ok := files[name]; !ok {
			t.Errorf("report is missing %s", name)
		}
	}
	for _, name := range []string{"logs/shell-f.log", "crashes/core-old.log", "sessions/ws4/s4.log", "goroutines-shell.txt"} {
		if _, ok := files[name]; ok {
			t.Errorf("report holds %s, which is beyond its bounds", name)
		}
	}
	core := files["logs/core.log"]
	if !strings.HasPrefix(core, "[first ") || !strings.HasSuffix(core, "CORE_TAIL settings_queued\n") || len(core) > reportLogTail+64 {
		t.Errorf("a large log must keep its newest end within the bound: %d bytes, starts %q", len(core), core[:min(len(core), 40)])
	}
	settings := files["settings-redacted.json"]
	for _, secret := range []string{"sk-SECRET", "PASSWORD", "HEADER-SECRET", "QUERY-SECRET", "ENV-SECRET", "ARG-SECRET"} {
		if strings.Contains(settings, secret) {
			t.Errorf("settings in the report hold %s:\n%s", secret, settings)
		}
	}
	if !strings.Contains(settings, `"dark"`) || !strings.Contains(settings, `"notify"`) || !strings.Contains(settings, "example.test") {
		t.Errorf("redaction removed ordinary settings:\n%s", settings)
	}
	summary := files["summary.txt"]
	for _, want := range []string{"This program: ", "Data folder: " + data, "Core: no answer", "Crash reports in the last 30 days: 1", "Session logs: 3", "Settings: included without secrets"} {
		if !strings.Contains(summary, want) {
			t.Errorf("summary is missing %q:\n%s", want, summary)
		}
	}
	if _, err := os.Stat(filepath.Join(data, "core.lock")); err == nil {
		t.Error("the report started a core")
	}
}
