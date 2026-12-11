package core

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"crude/core/coreprotocol"
	"crude/types/insight"
	"crude/types/setting"
	"crude/workspace"
	"crude/workspace/langserver"
	"crude/workspace/livedoc"
	"crude/workspace/localhistory"
)

func TestLSPTypedRenameRequiresCoreReviewInsteadOfRawShellEdits(t *testing.T) {
	a := &actor{ws: &workspace.Workspace{}}
	if _, ok := a.prepareLSP(coreprotocol.Request{Method: "lsp.rename"}); ok {
		t.Fatal("retired raw edit route is still admitted")
	}
	in := coreprotocol.RenamePreviewRequest{Source: insight.Source{DocumentID: "doc", Revision: 7, Kind: "canonical", Path: "/project/a.go"}, Line: 3, Col: 5, NewName: "renamed"}
	raw := mustTestPayload(in)
	var decoded coreprotocol.RenamePreviewRequest
	if err := coreprotocol.Decode(raw, &decoded); err != nil || !reflect.DeepEqual(decoded, in) {
		t.Fatal(decoded, err)
	}
	run, ok := a.prepareLSP(coreprotocol.Request{Method: coreprotocol.LSPPrepareRename, Payload: raw})
	if !ok {
		t.Fatal("reviewed rename route missing")
	}
	out := run(context.Background())
	if out.Error == nil || out.Error.Code != "review_failed" || len(out.Payload) != 0 {
		t.Fatal("missing document authority did not refuse the rename without a preview", out)
	}

	manager := langserver.New(nil)
	t.Cleanup(manager.Close)
	docs := livedoc.New(t.TempDir(), nil, manager)
	t.Cleanup(docs.Close)
	a.ws.LiveDocuments, a.ws.LSPMgr = docs, manager
	run, ok = a.prepareLSP(coreprotocol.Request{Method: coreprotocol.LSPPrepareRename, Payload: raw})
	if !ok {
		t.Fatal("reviewed rename route missing with document authority")
	}
	out = run(context.Background())
	if out.Error == nil || !errors.Is(out.Error, localhistory.ErrBackupUnavailable) ||
		out.Error.UserText() != "Local History could not save a backup." || len(out.Payload) != 0 {
		t.Fatal("missing backup authority did not refuse the rename with its own reason", out)
	}
}
func TestLSPPrepareWorkerCaptureAndCancellation(t *testing.T) {
	manager := langserver.New(nil)
	t.Cleanup(manager.Close)
	a := &actor{ws: &workspace.Workspace{RootPath: "/project", LSPMgr: manager}}
	run, ok := a.prepareLSP(coreprotocol.Request{Method: coreprotocol.LSPSnapshotMethod, Payload: mustTestPayload(coreprotocol.LSPRequest{})})
	if !ok {
		t.Fatal("snapshot unrecognized")
	}
	a.ws.LSPMgr = nil
	result := run(context.Background())
	if result.Error != nil {
		t.Fatal(result.Error)
	}
	var s coreprotocol.LSPSnapshot
	if err := coreprotocol.Decode(result.Payload, &s); err != nil || !s.Available {
		t.Fatal(s, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if r := run(ctx); r.Error == nil || r.Error.Code != "cancelled" {
		t.Fatal(r)
	}
	if _, ok := a.prepareLSP(coreprotocol.Request{Method: "lsp.arbitrary"}); ok {
		t.Fatal("open-ended dispatch")
	}
}
func TestLanguageToolControlRefusalCarriesWorkspaceGuidance(t *testing.T) {
	manager := langserver.New(nil)
	t.Cleanup(manager.Close)
	a := &actor{ws: &workspace.Workspace{LSPMgr: manager}}
	run, ok := a.prepareLSP(coreprotocol.Request{Method: coreprotocol.LSPControlServers, Payload: mustTestPayload(coreprotocol.LSPRequest{
		Control: insight.LSPServerControl{WorkspaceRoot: t.TempDir(), Action: "stop", All: true},
	})})
	if !ok {
		t.Fatal("language tool control route is missing")
	}
	result := run(t.Context())
	if result.Error == nil || result.Error.UserText() != "This workspace has changed. Open Language Tools again." {
		t.Fatalf("the shell cannot show how to recover from the stale selection: %+v", result.Error)
	}
}

func TestLSPSnapshotSettingsDetached(t *testing.T) {
	manager := langserver.New(nil)
	t.Cleanup(manager.Close)
	manager.SetSettings(setting.LSP{Languages: map[string]setting.LSPLanguage{"go": {Command: "test", Args: []string{"serve"}}}})
	s := lspSnapshot(manager)
	s.Settings.Languages["go"].Args[0] = "changed"
	if manager.Settings().Languages["go"].Args[0] != "serve" {
		t.Fatal("snapshot shared settings")
	}
}

func TestPassiveLSPReadsDoNotUseFileEffectLane(t *testing.T) {
	for _, method := range []string{coreprotocol.LSPRequestHover, coreprotocol.LSPRequestSignatureHelp, coreprotocol.LSPNavigationMethod, coreprotocol.LSPCompletionsMethod, coreprotocol.LSPInlayHintsMethod, coreprotocol.LSPSemanticMethod, coreprotocol.LSPSemanticReleaseMethod, coreprotocol.LSPCodeActions, coreprotocol.LSPSelectionFormattingMethod} {
		if !independentLSPRead(method) {
			t.Fatal("read blocks file effects", method)
		}
	}
	for _, method := range []string{coreprotocol.DocumentEdit, coreprotocol.LSPStop, coreprotocol.LSPRecheck, coreprotocol.LSPRestartAll, coreprotocol.LSPNotifyWatchedFilesChanged, coreprotocol.ReviewedEditApply, coreprotocol.LSPPrepareCodeAction, coreprotocol.LSPPrepareRename, "lsp.unknown"} {
		if independentLSPRead(method) {
			t.Fatal("effect escaped ordered owner", method)
		}
	}
}
