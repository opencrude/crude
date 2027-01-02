package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	captypes "crude/types/capability"
	"crude/types/setting"
	"crude/workspace"
)

func TestProjectToolDecisionsInertApplicationWriters(t *testing.T) {
	restore := setTestHome(t, t.TempDir())
	defer restore()
	if err := os.MkdirAll(filepath.Dir(ConfigPath()), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ConfigPath(), []byte(`{"capabilities":{"project_tool_decisions":{"z":"<value>","a":[1,2]}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	loaded := LoadFileConfig()
	if got := FileConfigToAppSettings(loaded).Capabilities.ProjectToolDecisions; got != nil {
		t.Fatalf("application decision exposed: %s", got)
	}
	application, err := New(Opts{FC: loaded})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = application.commitCorePreferences([]setting.Edit{{Path: []string{"editor", "tab_size"}, After: json.RawMessage(`6`)}}); err != nil {
		t.Fatalf("ordinary preference blocked: %v", err)
	}
	for _, path := range [][]string{{"capabilities"}, {"capabilities", "project_tool_decisions"}, {"capabilities", "project_tool_decisions", "x"}} {
		for _, value := range []json.RawMessage{nil, json.RawMessage(`{}`)} {
			if _, err := application.commitCorePreferences([]setting.Edit{{Path: path, After: value}}); err == nil {
				t.Fatalf("accepted authority write %v", path)
			}
		}
	}
	if err := SaveFileConfig(FileConfig{Editor: &setting.Editor{TabSize: 7}}); err != nil {
		t.Fatalf("full config save blocked: %v", err)
	}
	stored := LoadFileConfig()
	if stored.Editor == nil || stored.Editor.TabSize != 7 || stored.Capabilities == nil || len(stored.Capabilities.ProjectToolDecisions) == 0 {
		t.Fatalf("lost neighbor or inert data: %+v", stored)
	}
	forged := stored
	forged.Capabilities = &captypes.Settings{ProjectToolDecisions: json.RawMessage(`{"forged":true}`)}
	if err := SaveFileConfig(forged); err == nil {
		t.Fatal("full config accepted forged decision")
	}
}

func TestPreparedCapabilityCommitAcceptsUnchangedDurableSettings(t *testing.T) {
	restore := setTestHome(t, t.TempDir())
	defer restore()
	application, err := New(Opts{FC: DefaultFileConfig()})
	if err != nil {
		t.Fatal(err)
	}
	ws := workspace.NewWorkspace(t.TempDir(), "", "tester", setting.Settings{}, &appLogger{})
	defer ws.Close()
	application.configureWorkspace(ws)
	if _, err := ws.CapabilitySnapshot(t.Context()); err != nil {
		t.Fatal(err)
	}
	var captured setting.App
	prepared, err := ws.PrepareCapabilities(func(_ context.Context, before, after setting.App, scope captypes.Scope) (setting.App, error) {
		captured = before
		return application.commitCorePreferences(setting.Edits(before, after))
	})
	if err != nil {
		t.Fatal(err)
	}
	source := ws.AppDefaults().Capabilities.Sources[captypes.SkillsDirectorySourceID]
	source.Name = "My skill directory"
	_, _, _, published, err := prepared.PrepareAction(captypes.Action{Operation: "save-source", ID: source.ID, Kind: "source", Source: &source, Scope: captypes.ScopeApplication})(t.Context())
	if err != nil {
		t.Fatalf("unchanged durable settings refused capability publication: %v", err)
	}
	if published.Capabilities.Sources[source.ID].Name != source.Name || FileConfigToAppSettings(LoadFileConfig()).Capabilities.Sources[source.ID].Name != source.Name {
		t.Fatal("capability commit did not persist the selected source")
	}
	// A source edit is independent of theme, even from the earlier snapshot.
	after := captured
	after.Theme.Preset = "light"
	if _, err := application.commitCorePreferences(setting.Edits(captured, after)); err != nil {
		t.Fatalf("independent theme edit refused: %v", err)
	}
	if FileConfigToAppSettings(LoadFileConfig()).Capabilities.Sources[source.ID].Name != source.Name {
		t.Fatal("theme save erased source edit")
	}
}

func TestUpdatePreferenceSurvivesSaveReopenAndUnrelatedEdits(t *testing.T) {
	restore := setTestHome(t, t.TempDir())
	defer restore()
	application, err := New(Opts{FC: DefaultFileConfig()})
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"notify", "off"} {
		edit := setting.Edit{Path: []string{"updates", "mode"}, After: json.RawMessage(`"` + mode + `"`)}
		if _, err := application.commitCorePreferences([]setting.Edit{edit}); err != nil {
			t.Fatal(err)
		}
		if _, err := application.commitCorePreferences([]setting.Edit{{Path: []string{"editor", "tab_size"}, After: json.RawMessage(`6`)}}); err != nil {
			t.Fatal(err)
		}
		if got := FileConfigToAppSettings(LoadFileConfig()).Updates.ModeOrDefault(); got != mode {
			t.Fatalf("reopened update mode %q, want %q", got, mode)
		}
	}
}

// A voice choice was written to config.json, but the loader had no voice
// group: the page and the conversations went back to Automatic.
func TestVoicePreferenceSurvivesSaveReopenAndUnrelatedEdits(t *testing.T) {
	restore := setTestHome(t, t.TempDir())
	defer restore()
	application, err := New(Opts{FC: DefaultFileConfig()})
	if err != nil {
		t.Fatal(err)
	}
	read := true
	want := setting.Voice{
		Conversation:  setting.VoiceRoute{AccountID: "one", Model: "live", Voice: "cove"},
		Speech:        setting.VoiceRoute{AccountID: "two", Style: "calm", Speed: 1.25},
		Transcription: setting.VoiceRoute{AccountID: "three", Model: "listen"},
		Engine:        setting.VoiceEngineRelay, Turns: setting.VoiceTurnsPushToTalk, ReadReplies: &read, Language: "de",
	}
	before := application.committedDefaults()
	after := setting.CloneApp(before)
	after.Voice = want
	saved, err := application.commitCorePreferences(setting.Edits(before, after))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(saved.Voice, want) {
		t.Fatalf("the save answered with %+v, want %+v", saved.Voice, want)
	}
	if _, err := application.commitCorePreferences([]setting.Edit{{Path: []string{"editor", "tab_size"}, After: json.RawMessage(`6`)}}); err != nil {
		t.Fatal(err)
	}
	reopened, err := New(Opts{FC: LoadFileConfig()})
	if err != nil {
		t.Fatal(err)
	}
	if got := reopened.committedDefaults().Voice; !reflect.DeepEqual(got, want) {
		t.Fatalf("voice after a restart = %+v, want %+v", got, want)
	}
	// Restore defaults removes the group again.
	if _, err := reopened.commitCorePreferences([]setting.Edit{{Path: []string{"voice"}}}); err != nil {
		t.Fatal(err)
	}
	if got := FileConfigToAppSettings(LoadFileConfig()).Voice; !reflect.DeepEqual(got, setting.Voice{}) {
		t.Fatalf("voice after Restore defaults = %+v", got)
	}
}

// Every application settings group must pass through config.json in both
// directions. A group the file does not know is saved but never loaded.
func TestEverySettingsGroupPassesThroughTheConfigFile(t *testing.T) {
	// A workspace owns these two; config.json must not carry them.
	workspaceOwned := []string{"analysis", "prediction"}
	groups := func(typ reflect.Type) map[string]int {
		out := map[string]int{}
		for i := range typ.NumField() {
			if name, _, _ := strings.Cut(typ.Field(i).Tag.Get("json"), ","); name != "" && name != "-" {
				out[name] = i
			}
		}
		return out
	}
	file := groups(reflect.TypeFor[FileConfig]())
	base := reflect.ValueOf(FileConfigToAppSettings(FileConfig{}))
	for name, index := range groups(reflect.TypeFor[setting.App]()) {
		at, stored := file[name]
		if slices.Contains(workspaceOwned, name) {
			if stored {
				t.Errorf("config.json carries %q, which belongs to a workspace", name)
			}
			continue
		}
		if !stored {
			t.Errorf("config.json has no %q group: its choices are saved but never loaded", name)
			continue
		}
		var fc FileConfig
		fillSettings(reflect.ValueOf(&fc).Elem().Field(at), 0)
		loaded := FileConfigToAppSettings(fc)
		if reflect.DeepEqual(reflect.ValueOf(loaded).Field(index).Interface(), base.Field(index).Interface()) {
			t.Errorf("FileConfigToAppSettings drops %q", name)
		}
		var written FileConfig
		ApplyAppSettingsToFileConfig(&written, loaded)
		got := reflect.ValueOf(FileConfigToAppSettings(written)).Field(index).Interface()
		if !reflect.DeepEqual(got, reflect.ValueOf(loaded).Field(index).Interface()) {
			t.Errorf("ApplyAppSettingsToFileConfig drops part of %q", name)
		}
	}
}

// fillSettings gives every simple value under v a value that is not zero.
func fillSettings(v reflect.Value, depth int) {
	if !v.CanSet() || depth > 6 {
		return
	}
	switch v.Kind() {
	case reflect.Pointer:
		v.Set(reflect.New(v.Type().Elem()))
		fillSettings(v.Elem(), depth+1)
	case reflect.Struct:
		for _, field := range v.Fields() {
			fillSettings(field, depth+1)
		}
	case reflect.Map:
		if v.Type().Key().Kind() == reflect.String {
			element := reflect.New(v.Type().Elem()).Elem()
			fillSettings(element, depth+1)
			v.Set(reflect.MakeMap(v.Type()))
			v.SetMapIndex(reflect.ValueOf("sample").Convert(v.Type().Key()), element)
		}
	case reflect.String:
		v.SetString("sample")
	case reflect.Bool:
		v.SetBool(true)
	case reflect.Int, reflect.Int64:
		v.SetInt(7)
	case reflect.Float64:
		v.SetFloat(1.5)
	}
}

func TestHistorySettingsSparseApplicationRestart(t *testing.T) {
	defer setTestHome(t, t.TempDir())()
	application, err := New(Opts{FC: DefaultFileConfig()})
	if err != nil {
		t.Fatal(err)
	}
	from := setting.App{}
	to := setting.CloneApp(from)
	to.History = setting.History{Enabled: new(false), HiddenSources: []string{"codex"}, Folders: []setting.HistoryFolder{{Source: "pi", Path: t.TempDir()}}}
	if _, err := application.commitCorePreferences(setting.Edits(from, to)); err != nil {
		t.Fatal(err)
	}
	got, err := application.ReadStartupSettings(t.Context())
	if err != nil || !reflect.DeepEqual(got.History, to.History) {
		t.Fatal(got.History, err)
	}
	if _, err := application.commitCorePreferences([]setting.Edit{{Path: []string{"history", "enabled"}}}); err != nil {
		t.Fatal(err)
	}
	got = FileConfigToAppSettings(LoadFileConfig())
	to.History.Enabled = nil
	if !got.History.EnabledValue() || !reflect.DeepEqual(got.History, to.History) {
		t.Fatal(got.History)
	}
}

func TestErrandPreferencesReopenSparse(t *testing.T) {
	defer setTestHome(t, t.TempDir())()
	application, err := New(Opts{FC: DefaultFileConfig()})
	if err != nil {
		t.Fatal(err)
	}
	edits := []setting.Edit{{Path: []string{"agents", "errand_quiet"}, After: json.RawMessage("true")}, {Path: []string{"agents", "errand_project_offers"}, After: json.RawMessage("false")}}
	if _, err = application.commitCorePreferences(edits); err != nil {
		t.Fatal(err)
	}
	s := FileConfigToAppSettings(LoadFileConfig())
	p := setting.ResolveErrandPolicy(s)
	if !p.Quiet || p.ProjectOffers {
		t.Fatal(p)
	}
	if _, err = application.commitCorePreferences([]setting.Edit{{Path: edits[0].Path}}); err != nil {
		t.Fatal(err)
	}
	s = FileConfigToAppSettings(LoadFileConfig())
	if s.Agents.ErrandQuiet != nil || s.Agents.ErrandProjectOffers == nil || *s.Agents.ErrandProjectOffers {
		t.Fatal("reset changed a neighbor or retained a default")
	}
}

// The Compaction page is the only choice in the agents section here, so nothing
// else makes the file keep it.
func TestCompactionChoicesReopenSparse(t *testing.T) {
	defer setTestHome(t, t.TempDir())()
	application, err := New(Opts{FC: DefaultFileConfig()})
	if err != nil {
		t.Fatal(err)
	}
	edits := []setting.Edit{{Path: []string{"agents", "compaction", "writer"}, After: json.RawMessage(`"errand"`)}, {Path: []string{"agents", "compaction", "percent"}, After: json.RawMessage("0")}}
	if _, err = application.commitCorePreferences(edits); err != nil {
		t.Fatal(err)
	}
	if got := FileConfigToAppSettings(LoadFileConfig()).Agents.Compaction; got.Writer != setting.CompactionErrand || got.Percent == nil || *got.Percent != 0 {
		t.Fatalf("reopened compaction = %+v", got)
	}
	for _, edit := range edits {
		if _, err = application.commitCorePreferences([]setting.Edit{{Path: edit.Path}}); err != nil {
			t.Fatal(err)
		}
	}
	if got := FileConfigToAppSettings(LoadFileConfig()).Agents.Compaction; got != (setting.Compaction{}) {
		t.Fatalf("reset kept %+v", got)
	}
}

func TestAgentPreferencePatchRejectsUnknownAndFileOnlyPaths(t *testing.T) {
	for _, path := range [][]string{{"agents", "profiles", "default", "turn_logs"}, {"agents", "compaction", "typo"}, {"agents", "typo"}} {
		var current FileConfig
		edits := []setting.Edit{{Path: []string{"agents", "compaction", "writer"}, After: json.RawMessage(`"errand"`)}, {Path: path, After: json.RawMessage("true")}}
		if err := applyPreferenceEdits(&current, setting.App{}, edits); err == nil || current.Agents != nil || current.raw != nil {
			t.Errorf("invalid edit %v was not rejected atomically: %v", path, err)
		}
	}
}
