package settingspages

import (
	"slices"
	"strings"
	"testing"

	"crude/agent/provider"
	"crude/tui/rendering"
	"crude/tui/ui"
	"crude/types/setting"
)

// settingsForms returns every form of the Settings pages by name, with the
// options of each API format and the timeouts of an account.
func settingsForms(t *testing.T, scope setting.Scope) map[string]*ui.FormModel {
	t.Helper()
	m := newTestModel(t, setting.App{})
	if scope == setting.ScopeWorkspace {
		m = NewScoped(m.th, setting.App{}, nil, scope, setting.App{}, setting.WorkspaceOverrides{})
	}
	forms := map[string]*ui.FormModel{
		"timeouts":      formModel(dialerFields(nil)...),
		"auto reviewer": m.buildAutoReviewerForm(),
	}
	for _, category := range m.categories {
		if category.Form != nil {
			forms[category.Name] = category.Form
		}
	}
	for _, format := range provider.ProtocolList() {
		cfg := provider.DefaultTemplates()["openai"]
		cfg.APIStandard = format.Info().ID
		forms["API format "+cfg.APIStandard] = formModel(m.protocolFieldsFor("openai", cfg, "")...)
	}
	return forms
}

// A person must be able to read every setting on a phone: its name and each of
// its choices whole on one line, and its explanation in a few lines.
func TestSettingsTextFitsAPhone(t *testing.T) {
	const (
		width      = 41 // a 45 column phone without its margins
		helpLines  = 4
		choiceMark = 3 // the chevron or the check mark beside a choice
	)
	for _, scope := range []setting.Scope{setting.ScopeApplication, setting.ScopeWorkspace} {
		for name, form := range settingsForms(t, scope) {
			for _, field := range form.Fields() {
				room := width - 2
				if len(field.Options) == 2 || field.Type == ui.FieldToggle {
					room = width - ui.PhoneSwitchCols - 3
				}
				if w := rendering.VisibleWidth(field.Label); w > room {
					t.Errorf("%s: %q needs %d columns, has %d", name, field.Label, w, room)
				}
				for _, option := range field.Options {
					if w := rendering.VisibleWidth(option.Label); w > width-choiceMark {
						t.Errorf("%s: the choice %q of %q needs %d columns", name, option.Label, field.Label, w)
					}
				}
				if lines := rendering.WordWrap(field.Description, width); len(lines) > helpLines {
					t.Errorf("%s: the help of %q takes %d lines: %q", name, field.Label, len(lines), field.Description)
				}
			}
		}
	}
}

// Settings use the words of the person. These words name what happens inside
// Crude or in a protocol; the page explains the effect instead.
func TestSettingsUsePlainWords(t *testing.T) {
	jargon := []string{"backoff", "probe", "dial", "handshake", "budget", "inherit", "compaction", "truncat", "severity", "adaptive", "ceiling", "recall", "retention", "acquisition", "capabilities", "diagnostic", "cadence"}
	for name, form := range settingsForms(t, setting.ScopeApplication) {
		for _, field := range form.Fields() {
			texts := []string{field.Label, field.Description}
			for _, option := range field.Options {
				texts = append(texts, option.Label)
			}
			for _, text := range texts {
				words := strings.ToLower(text)
				if i := slices.IndexFunc(jargon, func(word string) bool { return strings.Contains(words, word) }); i >= 0 && field.ID != fieldProtocolZDR {
					t.Errorf("%s: %q says %q: %q", name, field.Label, jargon[i], text)
				}
			}
		}
	}
}

// Find knows the technical names too: people read them in the documentation of
// a proxy or a model.
func TestFindMatchesTheTechnicalName(t *testing.T) {
	forms := settingsForms(t, setting.ScopeApplication)
	for _, tc := range []struct{ form, query, want string }{
		{"Connection", "tls handshake", "Secure setup within"},
		{"Connection", "secure setup", "Secure setup within"},
		{"timeouts", "backoff", "Longest pause"},
		{"General", "model switch context", "When you change the model"},
	} {
		form := ui.NewForm("find", forms[tc.form], "", "", nil)
		finder := &pageFinder{form: form, list: ui.NewList("results", nil)}
		finder.search(tc.query)
		if !slices.ContainsFunc(finder.list.Items(), func(item ui.ListItem) bool { return item.Label == tc.want && !item.Header }) {
			t.Errorf("%q in %s did not find %q: %+v", tc.query, tc.form, tc.want, finder.list.Items())
		}
	}
}
