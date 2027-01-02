package settingspages

import (
	"encoding/json"
	"slices"
	"strconv"
	"testing"

	"crude/tui/theme"
	"crude/types/setting"
)

// Opening the page stores nothing. Each control stores its own choice, and the
// default value takes the choice out again.
func TestCompactionChoicesAreStoredOnlyWhenTheyDiffer(t *testing.T) {
	keep := setting.MinContextRetentionTokens
	for _, tc := range []struct {
		field, value string
		want         setting.Compaction
	}{
		{fieldCompactWriter, setting.CompactionNative, setting.Compaction{Writer: setting.CompactionNative}},
		{fieldCompactWriter, setting.CompactionErrand, setting.Compaction{Writer: setting.CompactionErrand}},
		{fieldCompactManual, "off", setting.Compaction{Manual: setting.CompactionManualAutomatic}},
		{fieldCompactAuto, "off", setting.Compaction{Percent: new(0)}},
		{fieldCompactAt, "70", setting.Compaction{Percent: new(70)}},
		{fieldCompactPrepare, "off", setting.Compaction{Prepare: setting.CompactionPartOff}},
		{fieldCompactErrand, "off", setting.Compaction{ErrandAfterWork: setting.CompactionPartOff}},
		{fieldCompactKeep, strconv.Itoa(keep), setting.Compaction{KeepTokens: &keep}},
		{fieldCompactRecord, "off", setting.Compaction{WorkRecord: setting.CompactionPartOff}},
	} {
		m := New(theme.DefaultDark(), setting.App{}, nil)
		m.SelectPage(PageCompaction)
		if got := m.AppSettings().Agents.Compaction; got != (setting.Compaction{}) || len(m.Edits()) != 0 {
			t.Fatalf("opening the page stored %+v %v", got, m.Edits())
		}
		initial := m.value(catCompaction, tc.field)
		m.SetValueForTest(catCompaction, tc.field, tc.value)
		got, _ := json.Marshal(m.AppSettings().Agents.Compaction)
		want, _ := json.Marshal(tc.want)
		if string(got) != string(want) {
			t.Errorf("%s=%s stored %s, want %s", tc.field, tc.value, got, want)
		}
		reopened := New(theme.DefaultDark(), m.AppSettings(), nil)
		if got := reopened.value(catCompaction, tc.field); got != tc.value {
			t.Errorf("%s reopened as %q, want %q", tc.field, got, tc.value)
		}
		m.SetValueForTest(catCompaction, tc.field, initial)
		if edits := m.Edits(); len(edits) != 0 {
			t.Errorf("%s: the default left edits %v", tc.field, edits)
		}
	}
}

func TestCompactionLimitIsOutOfUseWhileCrudeDoesNotCompact(t *testing.T) {
	m := New(theme.DefaultDark(), setting.App{}, nil)
	m.SelectPage(PageCompaction)
	m.SetValueForTest(catCompaction, fieldCompactAuto, "off")
	if !m.fieldAt(catCompaction, fieldCompactAt).Disabled {
		t.Fatal("the limit looks usable while automatic compaction is off")
	}
	m.SetValueForTest(catCompaction, fieldCompactAuto, "on")
	if m.fieldAt(catCompaction, fieldCompactAt).Disabled {
		t.Fatal("the limit stayed out of use")
	}
}

func TestWorkspaceCompactionOverridesAndResets(t *testing.T) {
	app := setting.App{Agents: setting.Agents{Compaction: setting.Compaction{Writer: setting.CompactionErrand, Prepare: setting.CompactionPartOff}}}
	stored := setting.WorkspaceOverrides{Agents: json.RawMessage(`{"compaction":{"writer":"provider"},"errand_quiet":true}`)}
	m := NewScoped(theme.DefaultDark(), setting.MergeAppWorkspace(app, stored), nil, setting.ScopeWorkspace, app, stored)
	if writer := m.value(catCompaction, fieldCompactWriter); writer != setting.CompactionNative || m.value(catCompaction, fieldCompactPrepare) != "off" {
		t.Fatalf("workspace compaction = %q, want its own writer and the inherited switch", writer)
	}
	m.SelectPage(PageCompaction)
	edits, ok := m.PageResetEdits()
	if !ok {
		t.Fatal("the page has no workspace reset")
	}
	if got := applyResetToOverrides(t, stored, edits); string(got.Agents) != `{"errand_quiet":true}` {
		t.Fatalf("Compaction reset left %s", got.Agents)
	}
	for _, term := range []string{"compaction", "Native only", "/compact", "work record"} {
		if !slices.Contains(searchPages(m, term), catCompaction) {
			t.Errorf("search for %q does not find Compaction", term)
		}
	}
}

func TestWorkspaceCanChooseAutomaticCompactionAgainstApplication(t *testing.T) {
	app := setting.App{Agents: setting.Agents{Compaction: setting.Compaction{Writer: setting.CompactionErrand, Manual: setting.CompactionManualAutomatic, Prepare: setting.CompactionPartOff, Percent: new(0), KeepTokens: new(9000)}}}
	open := func(ws setting.WorkspaceOverrides) *Model {
		return NewScoped(theme.DefaultDark(), setting.MergeAppWorkspace(app, ws), nil, setting.ScopeWorkspace, app, ws)
	}
	m := open(setting.WorkspaceOverrides{})
	m.SelectPage(PageCompaction)
	for id, value := range map[string]string{fieldCompactAuto: "on", fieldCompactWriter: setting.CompactionNativeThenErrand, fieldCompactPrepare: "on", fieldCompactManual: "on", fieldCompactKeep: ""} {
		m.SetValueForTest(catCompaction, id, value)
	}
	saved := m.Overrides()
	again := open(saved)
	for id, want := range map[string]string{fieldCompactAuto: "on", fieldCompactAt: "", fieldCompactWriter: setting.CompactionNativeThenErrand, fieldCompactPrepare: "on", fieldCompactManual: "on", fieldCompactKeep: ""} {
		if got := again.value(catCompaction, id); got != want {
			t.Errorf("%s reopened as %q, want %q; stored %s", id, got, want, saved.Agents)
		}
	}
	if edits := again.Edits(); len(edits) != 0 {
		t.Errorf("reopening wrote %v", edits)
	}
	again.SelectPage(PageCompaction)
	reset, _ := again.PageResetEdits()
	inherited := open(applyResetToOverrides(t, saved, reset))
	if inherited.value(catCompaction, fieldCompactAuto) != "off" || inherited.value(catCompaction, fieldCompactKeep) != "9000" {
		t.Fatal("reset did not restore application choices")
	}
}
