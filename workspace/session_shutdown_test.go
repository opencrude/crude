package workspace

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"crude/agent/provider"
	"crude/types/setting"
)

type shutdownRegistryLogger struct {
	testLogger
	errors []string
}

func (l *shutdownRegistryLogger) Error(_, msg string, _ ...any) {
	l.errors = append(l.errors, msg)
}

func TestCloseAllSessionsSyncsFinalMetadataWithoutReadingClosedDB(t *testing.T) {
	setTestHome(t)
	log := &shutdownRegistryLogger{}
	w := NewWorkspace(t.TempDir(), "history-model", "tester", setting.Settings{}, log)
	t.Cleanup(w.Close)
	w.SetAppDefaults(setting.App{LocalHistory: setting.LocalHistory{Enabled: "off"}})
	w.SetBackendConfig(historyE2EConfig("http://127.0.0.1:1"), t.TempDir())
	w.SetEventSender(&historyE2ESender{events: make(chan historyE2EEvent, 1024)})
	created := w.NewAgentSession()
	if created.Error != "" {
		t.Fatal(created.Error)
	}
	owner := w.SessionsByID[created.SessionID]
	db := owner.DB
	intent, err := w.PrepareAgentInputAdmission(created.OrchID, provider.PlainInput("saved input during shutdown"), 1)
	if err != nil {
		t.Fatal(err)
	}
	// Close must preserve a prepared input before mirroring final metadata, but
	// must not launch a provider request. Syncing before close would miss this.
	w.CloseAllSessions()
	if len(log.errors) != 0 {
		t.Fatalf("shutdown emitted registry errors: %v", log.errors)
	}
	if err := db.PingContext(context.Background()); err == nil {
		t.Fatal("shutdown left the session DB open")
	}
	if result := owner.backend.CommitInputAdmission(context.Background(), intent); result.Status != InputAdmissionPreservationPending {
		t.Fatalf("shutdown did not preserve its prepared input: %+v", result)
	}
	metas, err := w.WorkspaceDB.ListSessions()
	if err != nil || len(metas) != 1 || !strings.Contains(metas[0].FirstPrompt.String, "saved input during shutdown") || metas[0].MessageCount == 0 {
		t.Fatalf("final registry missed preserved input: %+v err=%v", metas, err)
	}
}

func TestIncognitoShutdownAfterSettingsDoesNotPreserveInput(t *testing.T) {
	setTestHome(t)
	w := NewWorkspace(t.TempDir(), "history-model", "tester", setting.Settings{}, testLogger{})
	t.Cleanup(w.Close)
	w.SetAppDefaults(setting.App{LocalHistory: setting.LocalHistory{Enabled: "off"}, UI: setting.UI{SessionClear: setting.SessionClear{KeepMemory: true, KeepBoard: true, KeepPrompts: true}}})
	w.SetBackendConfig(historyE2EConfig("http://127.0.0.1:1"), t.TempDir())
	w.SetEventSender(&historyE2ESender{events: make(chan historyE2EEvent, 1024)})
	created := w.NewAgentSession()
	if created.Error != "" {
		t.Fatal(created.Error)
	}
	session := w.SessionsByID[created.SessionID]
	backend := session.backend
	settings := backend.SettingsSnapshot()
	settings.SessionTurnLogs = new(true)
	if err := backend.HandleSettingsSave(settings); err != nil {
		t.Fatal(err)
	}
	enable, err := w.PrepareIncognito(created.SessionID, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := enable(t.Context()); err != nil {
		t.Fatal(err)
	}
	w.ApplyIncognito(created.SessionID, true)
	disable, err := w.PrepareIncognito(created.SessionID, false)
	if err != nil {
		t.Fatal(err)
	}
	if err = disable(t.Context()); err != nil {
		t.Fatal(err)
	}
	w.ApplyIncognito(created.SessionID, false)
	if after := backend.SettingsSnapshot(); after.SessionTurnLogs == nil || !*after.SessionTurnLogs || after.SessionMemoryEnabled != nil {
		t.Fatal("privacy switch lost the original preferences")
	}
	if err = enable(t.Context()); err != nil {
		t.Fatal(err)
	}
	w.ApplyIncognito(created.SessionID, true)
	if _, err := backend.ResetSettingsSnapshot(); err != nil {
		t.Fatal(err)
	}
	prefs := backend.SettingsSnapshot()
	if prefs.SessionTurnLogs == nil || *prefs.SessionTurnLogs || prefs.SessionMemoryEnabled == nil || *prefs.SessionMemoryEnabled {
		t.Fatal("reset loosened privacy")
	}
	if _, err := w.PrepareAgentInputAdmission(created.OrchID, provider.PlainInput("private shutdown input"), 1); err != nil {
		t.Fatal(err)
	}
	w.CloseAllSessions()
	if err := w.LastRegistryError(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(w.WorkspaceDir, "sessions", created.SessionID+".db")); !os.IsNotExist(err) {
		t.Fatal("private session persisted", err)
	}
	if rows, err := w.WorkspaceDB.ListSessions(); err != nil || len(rows) != 0 {
		t.Fatal("private session in registry", err)
	}
}
