package workspace

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"crude/workspace/docsave"

	"crude/agent/provider"
	"crude/agent/session"
	"crude/agent/tools"
	"crude/internal/logger"
	"crude/internal/providersim"
	"crude/types/setting"
	"crude/workspace/fileio"
	"crude/workspace/localhistory"
)

func TestSharedReaderPatchHasProductionUndoInsideAndOutsideWorkspace(t *testing.T) {
	home, project, outside := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	insidePath := filepath.Join(project, "inside.txt")
	outsidePath := filepath.Join(outside, "outside.txt")
	for _, path := range []string{insidePath, outsidePath} {
		if err := os.WriteFile(path, []byte("old\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		reader, err := fileio.OpenReadSharedDelete(path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = reader.Close() })
	}
	patch := "*** Begin Patch\n*** Update File: inside.txt\n@@\n-old\n+new\n" +
		"*** Update File: " + filepath.ToSlash(outsidePath) + "\n@@\n-old\n+new\n*** End Patch"
	server := providersim.New(t)
	server.Respond(func(request providersim.Request) providersim.Turn {
		if request.Index == 1 {
			args, _ := json.Marshal(map[string]string{"input": patch})
			return providersim.CallTools(providersim.ToolCall{ID: "patch-shared", Name: "apply_patch", Arguments: string(args)})
		}
		return providersim.Text("patched")
	})
	cfg := historyE2EConfig(server.BaseURL(providersim.Chat))
	profile := cfg.Agents.Profiles["default"]
	category := profile.Categories[session.CategoryDefault]
	category.Model = "gpt-5.5"
	profile.Categories[session.CategoryDefault] = category
	ws := NewWorkspace(project, "gpt-5.5", "tester", setting.Settings{}, &testLogger{})
	t.Cleanup(ws.Close)
	ws.SetAppDefaults(setting.App{LocalHistory: setting.LocalHistory{Enabled: "on", UseGitIgnore: "on", CaptureExternalChanges: "on", SafetySnapshotBeforeRestore: "on", MaxFileSizeMB: 10}})
	frontend, err := ws.CreateSession(cfg, home)
	if err != nil {
		t.Fatal(err)
	}
	frontend.backend.SetYolo(true)
	sender := &historyE2ESender{events: make(chan historyE2EEvent, 128)}
	orch, err := ws.StartOrchestrator(frontend.SessionID, sender)
	if err != nil {
		t.Fatal(err)
	}
	if !frontend.backend.SubmitInput(orch.ID, provider.PlainInput("patch both files")) {
		t.Fatal("patch turn was not admitted")
	}
	waitHistoryAgentDone(t, sender, orch.ID)
	for _, path := range []string{insidePath, outsidePath} {
		data, err := os.ReadFile(path)
		if err != nil || string(data) != "new\n" {
			t.Fatalf("patched %s = %q, %v", path, data, err)
		}
	}
	scopes := waitAgentHistoryScopes(t, ws.HistoryService, frontend.SessionID, orch.ID)
	plan, err := ws.HistoryService.PlanAgentRestore(context.Background(), frontend.SessionID, scopes[0].MessageID, orch.ID)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{"inside.txt": true, filepath.ToSlash(filepath.Clean(outsidePath)): true}
	var choices []localhistory.RestoreChoice
	for _, change := range plan.Changes {
		if !want[change.Path] || change.ConflictReason != "" {
			t.Fatalf("unexpected undo path: %+v", change)
		}
		choices = append(choices, localhistory.RestoreChoice{Path: change.Path})
	}
	if len(choices) != 2 {
		t.Fatalf("undo paths = %+v", choices)
	}
	if _, err := ws.ApplyHistoryRestoreChoices(t.Context(), plan.ID, choices); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{insidePath, outsidePath} {
		data, err := os.ReadFile(path)
		if err != nil || string(data) != "old\n" {
			t.Fatalf("undone %s = %q, %v", path, data, err)
		}
	}
}

func TestPatchWithSharedReaderReconcilesDirtyDocument(t *testing.T) {
	for _, tc := range []struct {
		name, patch, want string
		conflict          bool
	}{
		{"merge", "*** Begin Patch\n*** Update File: text.txt\n@@\n-three\n+THREE\n*** End Patch", "ONE\ntwo\nTHREE\n", false},
		{"conflict", "*** Begin Patch\n*** Update File: text.txt\n@@\n-one\n+external\n*** End Patch", "ONE\ntwo\nthree\n", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, snap, owner, _ := documentFixture(t, "one\ntwo\nthree\n")
			documentEdit(t, s, owner, snap.ID, "mine", 1, 0, 3, "ONE")
			reader, err := fileio.OpenReadSharedDelete(snap.Path)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = reader.Close() }()
			lg, err := logger.New(logger.Options{HomeDir: t.TempDir()})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = lg.Close() })
			root := filepath.Dir(snap.Path)
			result := tools.ExecuteWithJSONOptions("apply_patch", map[string]any{"input": tc.patch}, nil,
				fileio.NewEditor("document-patch", lg), false, lg, t.Context(), &tools.ToolOptions{WorkDir: root})
			if strings.HasPrefix(result.Content, "Error:") {
				t.Fatalf("patch failed: %s", result.Content)
			}
			old, err := io.ReadAll(reader)
			if err != nil || string(old) != "one\ntwo\nthree\n" {
				t.Fatalf("held reader = %q, %v", old, err)
			}
			if err := s.ReconcileDisk(context.Background(), snap.ID); err != nil {
				t.Fatal(err)
			}
			current := documentText(t, s, snap.ID, tc.want)
			if current.Conflict != tc.conflict || !current.Dirty {
				t.Fatalf("dirty document state = %+v", current)
			}
			_, err = s.Save(context.Background(), owner, snap.ID, current.Revision, docsave.Manual)
			if tc.conflict && err == nil {
				t.Fatal("save overwrote the conflicting patch")
			}
			if !tc.conflict && err != nil {
				t.Fatalf("save after merge: %v", err)
			}
		})
	}
}
