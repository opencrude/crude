package remote

import (
	"encoding/json"
	"fmt"
	"testing"

	"crude/core/coreprotocol"
	"crude/core/shellport"
	"crude/types/setting"
)

func TestRemoteEffectiveSettingsPreserveNonInheritedWorkspaceTrust(t *testing.T) {
	w := &Workspace{}
	w.settings = &settingsReplica{w: w}
	application := setting.App{Analysis: setting.DefaultWorkspaceAnalysis()}
	effective := setting.MergeAppWorkspace(application, setting.WorkspaceOverrides{
		Analysis: json.RawMessage(`{"trust":"trusted"}`),
	})
	w.settings.install(settingsSnapshot{fetch: coreprotocol.SettingsFetchResult{
		Application: application, Effective: effective,
	}})
	if got := w.LoadAppSettings(); got.Analysis.Trust != setting.AnalysisTrusted {
		t.Fatal("replica re-merged an already-effective workspace choice as application defaults", got.Analysis)
	}
	if got := w.AppDefaults(); got.Analysis.Trust != setting.AnalysisUndecided {
		t.Fatal("application observation exposed a workspace grant", got.Analysis)
	}
	if got := w.AnalysisSettings(); got != w.LoadAppSettings().Analysis {
		t.Fatal("tick read differs from the effective settings", got)
	}
	off := false
	effective.Analysis.Trust = setting.AnalysisRestricted
	effective.UI.DesktopNotifications = setting.DesktopNotifications{AwayMinutes: 7, Enabled: &off}
	w.settings.install(settingsSnapshot{fetch: coreprotocol.SettingsFetchResult{Application: application, Effective: effective}})
	if away, active := w.DesktopPresencePreferences(); away != 7 || active || w.AnalysisSettings().Trusted() {
		t.Fatal("passive reads retained an old preference or trust grant", away, active)
	}
}

func BenchmarkTickPreferenceReads(b *testing.B) {
	w := &Workspace{}
	w.settings = &settingsReplica{w: w}
	var effective setting.App
	setting.ApplyAppDefaults(&effective)
	accounts := map[string]coreprotocol.AccountView{}
	for i := range 12 {
		id := fmt.Sprint(i)
		accounts[id] = coreprotocol.AccountView{ID: id, APIKeyPresent: true}
	}
	w.settings.install(settingsSnapshot{fetch: coreprotocol.SettingsFetchResult{Accounts: accounts, Effective: effective}})
	b.ReportAllocs()
	for b.Loop() {
		_ = w.AnalysisSettings().Trusted()
		_, _ = w.DesktopPresencePreferences()
		_, _ = w.DesktopPresencePreferences()
	}
}

func TestErrandSettingsChangeAfterReplicaInstall(t *testing.T) {
	w := &Workspace{}
	w.settings = &settingsReplica{w: w}
	p := setting.ErrandPolicy{Generation: 7, Quiet: true, Investigation: true, ProjectOffers: true, Suggestions: setting.PredictionType}
	batch := publicationBatch{topic: coreprotocol.TopicSettings, state: coreprotocol.WorkspaceState{Settings: &coreprotocol.SettingsFetchResult{ErrandPolicy: p}, AgentDefaults: &setting.Agents{}}}
	for n := range 2 {
		applied, err := w.applyState(batch)
		if err != nil {
			t.Fatal(err)
		}
		seen := 0
		for _, msg := range applied.Follow {
			if event, ok := msg.(shellport.ErrandPolicyChangedMsg); ok {
				seen++
				if event.Owner != w || event.Policy != p || w.ErrandPolicy() != p {
					t.Fatal(event)
				}
			}
		}
		if seen != 1-n {
			t.Fatal(seen)
		}
	}
}
