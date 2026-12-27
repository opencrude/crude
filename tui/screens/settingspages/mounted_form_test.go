package settingspages

import (
	"slices"
	"testing"

	"crude/agent/provider"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/setting"
)

// change edits a value the way a mounted control does: in the form that the
// screen shows, then with the action that the control sends.
func change(t *testing.T, s *WorkspaceSettingsSurface, id, value string) {
	t.Helper()
	for _, field := range s.form.FieldStates() {
		if field.ID == id {
			s.form.SetValueForTest(id, ui.StringValue(value))
			s.HandleAction(ui.EventContext{}, ui.Action{ID: "form.changed", Payload: id})
			return
		}
	}
	t.Fatalf("the page shows no %s", id)
}

func chatGPTAccounts() map[string]provider.Account {
	return map[string]provider.Account{"yek": {ID: "yek", Label: "Yek", ProviderID: "chatgpt", OAuth: &provider.OAuthCredentials{AccessToken: "x"}}}
}

// The first voice account was saved. The page then kept its old rows: the
// next accounts looked chosen but were never saved, and no voices appeared.
func TestVoicePageSavesEachChoiceWhileItStaysOpen(t *testing.T) {
	m := New(theme.DefaultDark(), setting.App{Accounts: chatGPTAccounts()}, nil)
	m.SelectCategory(catVoice)
	s := NewSurface(theme.DefaultDark(), m)
	for _, r := range slices.Backward(voiceRoutes) {
		change(t, s, voiceField(r.key, "account"), "yek")
	}
	if s.form.Field(voiceField("speech", "voice")) == nil {
		t.Error("the page does not offer the voices of the chosen account")
	}
	change(t, s, voiceField("speech", "voice"), "cove")
	change(t, s, fieldVoiceTurns, setting.VoiceTurnsPushToTalk)
	got := m.AppSettings().Voice
	if got.Conversation.AccountID != "yek" || got.Speech.AccountID != "yek" || got.Speech.Voice != "cove" || got.Transcription.AccountID != "yek" || got.Turns != setting.VoiceTurnsPushToTalk {
		t.Errorf("the page saves %+v", got)
	}
}

// A choice may replace the form of its page. The screen must then show and
// edit the new form, on every page.
func TestEveryPageEditsTheFormItSaves(t *testing.T) {
	for _, scope := range []setting.Scope{setting.ScopeApplication, setting.ScopeWorkspace} {
		app := setting.App{Accounts: chatGPTAccounts()}
		setting.ApplyAppDefaults(&app)
		m := NewScoped(theme.DefaultDark(), app, nil, scope, app, setting.WorkspaceOverrides{})
		changed := 0
		for page := range m.Categories() {
			m.SelectCategory(page)
			s := NewSurface(theme.DefaultDark(), m)
			if m.selected != page || s.form.FieldStates() == nil {
				continue // a list page, which owns its own editor
			}
			var ids []string
			for _, field := range s.form.FieldStates() {
				if !field.ReadOnly && !field.Disabled && len(field.Options) > 1 {
					ids = append(ids, field.ID)
				}
			}
			for _, id := range ids {
				field := s.form.Field(id)
				if field == nil {
					continue // an earlier choice removed this row
				}
				state := field.FieldState()
				i := slices.IndexFunc(state.Options, func(o ui.FormOption) bool { return !o.Disabled && o.ID != state.Value.String() })
				if i < 0 {
					continue
				}
				change(t, s, id, state.Options[i].ID)
				changed++
				for _, shown := range s.form.FieldStates() {
					if saved := m.categories[page].Form.Field(shown.ID); saved != nil && saved != shown {
						t.Fatalf("%s: after a change of %s the screen edits an old copy of %s", m.categories[page].Name, id, shown.ID)
					}
				}
			}
		}
		if changed < 40 {
			t.Errorf("%s: only %d choices were tried", scope, changed)
		}
	}
}
