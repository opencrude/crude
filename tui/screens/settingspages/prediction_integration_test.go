package settingspages

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/control"
	"crude/types/setting"
)

// These tests construct the real settings model, unlike the independent
// prediction-only body tests. A missing category/collector/path hook must fail.
func TestPredictionProductNativeEntryAndAuthority(t *testing.T) {
	for _, size := range []ui.Size{{W: 160, H: 40}, {W: 80, H: 24}} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			m := NewScoped(theme.DefaultDark(), setting.App{}, nil,
				setting.ScopeWorkspace, setting.App{}, setting.WorkspaceOverrides{})
			m.SelectCategory(catErrandPage)
			form := m.categories[catErrandPage].Form
			for _, id := range []string{"prediction.mode", "prediction.hourly_token_limit"} {
				if form.Field(id) == nil {
					t.Fatal("Errand omitted the native prediction preference", id)
				}
			}
			s := NewSurface(theme.DefaultDark(), m)
			host := ui.NewHost(theme.DefaultDark(), s)
			s.SetFocusHandler(func(id ui.ComponentID) { host.Focus(id) })
			host.Resize(size.W, size.H)
			host.Layout()
			s.FocusForm()
			if !s.agents.form.FocusField("prediction.mode") {
				t.Fatal("the Errand page cannot focus the prediction row")
			}
			host.MarkLayout()
			host.Layout()
			host.Handle(tea.KeyPressMsg{Code: tea.KeyRight})
			if got := m.AppSettings().Prediction; got.Mode != setting.PredictionAsk || got.HourlyTokenLimit != setting.DefaultPredictionHourlyTokens {
				t.Fatal("real form key did not collect the offered hourly limit", got)
			}
			// A deliberately zero limit must still refuse Save through the real surface.
			m.SetValueForTest(catErrandPage, "prediction.hourly_token_limit", "0")
			if _, ok := m.PrepareSave(); ok ||
				m.Saving() || m.SaveError() == "" {
				t.Fatal("native Save admitted an enabled prediction with no explicit cap")
			}
			m.SetValueForTest(catErrandPage, "prediction.hourly_token_limit", "4200")
			form.ValidateAll()
			if form.AnyErrors() {
				t.Fatal("correcting the native cap left a validation error")
			}
			buf := surface.NewCellBuffer(size.W, size.H)
			host.Layout()
			host.Paint(buf)
			if !strings.Contains(bufferPlain(buf), "Errand suggestions") {
				t.Fatal("native scrolled prediction row was not painted", bufferPlain(buf))
			}
			for _, id := range []string{"prediction.mode", "prediction.hourly_token_limit"} {
				active := s.ActiveForm()
				if host.Component(active.ID()) != active || active.Field(id) == nil || active.Field(id).FieldState() != form.Field(id) {
					t.Fatalf("the mounted form lost %s", id)
				}
				component := active.Field(id).ID()
				if _, path := s.controlField(component); path != id {
					t.Fatal("prediction row has no exact canonical control path", id, path)
				}
				if effect, human, err := s.ControlMetadata(component, "form.changed"); err != nil ||
					effect != control.Authority || !human || s.ControlValueAllowed(component) {
					t.Fatal("generic controls acquired prediction authority", id, effect, human, err)
				}
			}
			foundMode, foundCap := false, false
			for _, edit := range m.Edits() {
				switch strings.Join(edit.Path, ".") {
				case "prediction.mode":
					foundMode = string(edit.After) == `"ask"`
				case "prediction.hourly_token_limit":
					foundCap = string(edit.After) == "4200"
				}
			}
			if !foundMode || !foundCap {
				t.Fatal("actual preference Save payload lost the explicit prediction choices", m.Edits())
			}
		})
	}
}

func TestPredictionProductApplicationAndScopeCannotCarryConsent(t *testing.T) {
	forged := setting.App{Prediction: setting.WorkspacePrediction{
		Mode: setting.PredictionType, HourlyTokenLimit: 4200,
	}}
	m := NewScoped(theme.DefaultDark(), forged, nil, setting.ScopeApplication, forged, setting.WorkspaceOverrides{})
	for _, scope := range []setting.Scope{setting.ScopeApplication, setting.ScopeWorkspace, setting.ScopeApplication} {
		m.SetScope(scope)
		if got := m.AppSettings().Prediction; got != setting.DefaultWorkspacePrediction() {
			t.Fatal("application snapshot or direct scope transition granted source egress", scope, got)
		}
		for _, edit := range m.Edits() {
			if edit.Path[0] == "prediction" {
				t.Fatal("scope transition created a prediction authority edit", edit)
			}
		}
	}
	m.SetValueForTest(catEditor, "tab-size", "7")
	if m.AppSettings().Editor.TabSize != 7 {
		t.Fatal("workspace-only prediction controls blocked ordinary preferences")
	}
}

func TestPredictionNativeCorrectionRevalidatesRetainedSiblingFields(t *testing.T) {
	m := NewScoped(theme.DefaultDark(), setting.App{}, nil,
		setting.ScopeWorkspace, setting.App{}, setting.WorkspaceOverrides{})
	form := m.categories[catErrandPage].Form
	form.SetValue(fieldPredictionLimit, ui.StringValue("0"))
	form.SetValue(fieldPredictionMode, ui.StringValue("ask"))
	if !form.AnyErrors() {
		t.Fatal("native incomplete enable did not retain a validation error")
	}
	form.SetValue(fieldPredictionLimit, ui.StringValue("4200"))
	if form.AnyErrors() {
		t.Fatal("native limit correction left obsolete sibling validation errors")
	}
}

func TestPredictionProductResetOwnsConsentButPreservesNeighbors(t *testing.T) {
	var app setting.App
	setting.ApplyAppDefaults(&app)
	stored := setting.WorkspaceOverrides{
		Prediction: json.RawMessage(`{"mode":"ask","hourly_token_limit":4200}`),
		LSP:        json.RawMessage(`{"enabled":false,"languages":{"go":{"enabled":false}}}`),
	}
	m := NewScoped(theme.DefaultDark(), setting.MergeAppWorkspace(app, stored), nil,
		setting.ScopeWorkspace, app, stored)
	m.SelectCategory(catErrandPage)
	m.SetValueForTest(catEditor, "tab-size", "7")
	edits, ok := m.PageResetEdits()
	if !ok {
		t.Fatal("Errand reset unavailable")
	}
	nextStored := applyResetToOverrides(t, stored, edits)
	if len(nextStored.Prediction) != 0 || string(nextStored.LSP) != string(stored.LSP) {
		t.Fatal("reset retained prediction consent or consumed Code Intelligence", nextStored)
	}
	next := m.SectionResetModel(app, setting.MergeAppWorkspace(app, nextStored), nextStored, catErrandPage)
	if next.AppSettings().Prediction != setting.DefaultWorkspacePrediction() || next.AppSettings().Editor.TabSize != 7 {
		t.Fatal("reset revived consent or consumed an unrelated private draft")
	}
	for _, edit := range next.Edits() {
		if edit.Path[0] == "prediction" || edit.Path[0] == "lsp" {
			t.Fatal("rebased reset replayed the old Errand draft", edit)
		}
	}
	appModel := NewScoped(theme.DefaultDark(), app, nil, setting.ScopeApplication, app, stored)
	if !appModel.workspaceOverridesPage(catErrandPage) {
		t.Fatal("prediction workspace choices are absent from the Errand marker")
	}
	for _, term := range []string{"Errand suggestions", "prediction.mode", "Hourly limit"} {
		if !slices.Contains(searchPages(m, term), catErrandPage) {
			t.Fatal("prediction preference was undiscoverable in settings search", term)
		}
	}
}
