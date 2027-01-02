package settingspages

import (
	"testing"

	"crude/tui/theme"
	"crude/types/setting"
)

// A page without a draft takes the saved values, and a page with one is left
// to its person.
func TestRefreshCleanPreferencesAdoptsOnlyWithoutADraft(t *testing.T) {
	saved := setting.App{}
	page := NewPage(theme.DefaultDark(), New(theme.DefaultDark(), saved, nil), "settings/1", "crude")
	page.Model().SelectPage(PageGeneral)
	if page.RefreshCleanPreferences(saved, saved, setting.WorkspaceOverrides{}) {
		t.Fatal("the same settings rebuilt the page")
	}
	saved.UI.ChatView = setting.ChatViewFull
	if !page.RefreshCleanPreferences(saved, saved, setting.WorkspaceOverrides{}) {
		t.Fatal("the page kept an old value")
	}
	if got := page.Model().AppSettings().UI.ChatView; got != setting.ChatViewFull || len(page.Model().Edits()) != 0 {
		t.Fatalf("chat view %q with edits %+v", got, page.Model().Edits())
	}
}

// BenchmarkRefreshCleanPreferences is what each open settings page does on the
// UI thread when any setting changes.
func BenchmarkRefreshCleanPreferences(b *testing.B) {
	saved := setting.App{}
	page := NewPage(theme.DefaultDark(), New(theme.DefaultDark(), saved, nil), "settings/1", "crude")
	page.Model().SelectPage(PageGeneral)
	b.ReportAllocs()
	for b.Loop() {
		page.RefreshCleanPreferences(saved, saved, setting.WorkspaceOverrides{})
	}
}
