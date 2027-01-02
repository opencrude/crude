package app

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"maps"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"crude/agent/provider"
	"crude/agent/session"
	"crude/core"
	"crude/core/coreclient"
	"crude/core/shellport"
	"crude/core/shellport/remote"
	"crude/internal/network"
	"crude/tui/screens/settingspages"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/setting"
	"crude/workspace"
	"crude/workspace/eventbus"
)

// settingsSweep is one shell on one core over the real wire and the real
// config file. Restart opens both again from what is on disk.
type settingsSweep struct {
	t       *testing.T
	root    string
	runtime *core.Runtime
	port    *remote.Workspace
	end     func()
}

func (s *settingsSweep) start() {
	s.t.Helper()
	application, err := New(Opts{FC: LoadFileConfig()})
	if err != nil {
		s.t.Fatal(err)
	}
	s.runtime, err = core.New(func(path string) (*workspace.Workspace, error) { return application.newWorkspace(path, &appLogger{}) }, filepath.Join(s.t.TempDir(), "receipts.db"))
	if err != nil {
		s.t.Fatal(err)
	}
	s.port, err = remote.Attach(s.t.Context(), remote.Options{Root: s.root, Dial: func(ctx context.Context, id string) (*coreclient.Client, error) {
		server, wire := net.Pipe()
		go func() { _ = core.ServeConnection(context.Background(), s.runtime, server) }()
		return coreclient.Dial(ctx, coreclient.SingleCarrier(wire), id)
	}})
	if err != nil {
		s.t.Fatal(err)
	}
	// The shell applies what the core publishes on its update loop.
	updates := make(sweepUpdates, 256)
	bus := eventbus.New()
	bus.SetSink(updates)
	s.port.SetEventBus(bus)
	s.port.StartReplica()
	port, done := s.port, make(chan struct{})
	s.end = sync.OnceFunc(func() { close(done) })
	go func() {
		for {
			select {
			case msg := <-updates:
				switch value := msg.(type) {
				case shellport.ReplicaChangesMsg:
					port.ApplyReplicaChanges(value)
				case shellport.LiveDocumentsChangedMsg:
					value.Done(nil)
				case shellport.DocumentInsightMsg:
					value.Done(nil)
				}
			case <-done:
				return
			}
		}
	}()
}

type sweepUpdates chan any

func (u sweepUpdates) Send(msg any) { u <- msg }

func (s *settingsSweep) stop() {
	_ = s.port.Close()
	s.end()
	_ = s.runtime.Close()
}

// open builds the page as the shell does when a person opens Settings.
func (s *settingsSweep) open(scope setting.Scope) *settingspages.Model {
	application, effective := s.port.AppDefaults(), s.port.LoadAppSettings()
	working := application
	if scope == setting.ScopeWorkspace {
		working = effective
	}
	return settingspages.NewScoped(theme.DefaultDark(), working, nil, scope, application, s.port.LoadWorkspaceOverrides())
}

// save runs the page's own automatic save. It reports why nothing was saved.
func (s *settingsSweep) save(m *settingspages.Model) error {
	msg, ok := m.PrepareSave()
	if !ok {
		if m.SaveError() != "" {
			return fmt.Errorf("the page refused to save: %s", m.SaveError())
		}
		return fmt.Errorf("the page found nothing to save")
	}
	result := s.port.PreparePreferencesSave(msg.Scope, msg.Edits)()
	m.FinishSave(result.Err)
	if result.Err != nil {
		return result.Err
	}
	return result.RefreshErr
}

type sweepField struct {
	page int
	name string // the page name, for messages
	id   string
}

func (f sweepField) String() string { return f.name + "/" + f.id }

func (f sweepField) state(m *settingspages.Model) *ui.FieldState {
	if form := m.Categories()[f.page].Form; form != nil {
		return form.Field(f.id)
	}
	return nil
}

// sweepFields lists every value a person can change on the pages.
func sweepFields(m *settingspages.Model) []sweepField {
	var out []sweepField
	for page, category := range m.Categories() {
		if category.Form == nil || category.Name == "Accounts" {
			continue // an account saves with its own transaction
		}
		for _, field := range category.Form.Fields() {
			switch field.Type {
			case ui.FieldNav, ui.FieldSeparator, ui.FieldSpacer, ui.FieldAction, ui.FieldQR:
				continue
			}
			if !field.ReadOnly && !field.Disabled {
				out = append(out, sweepField{page: page, name: category.Name, id: field.ID})
			}
		}
	}
	return out
}

// sweepValues are other valid values for a field: every choice of a list, or
// text the field accepts.
func sweepValues(m *settingspages.Model, f sweepField) []ui.FieldValue {
	original := f.state(m).Value
	if f.id == "network-proxy-password" { // it needs a user name first
		m.Categories()[f.page].Form.SetValue("network-proxy-user", ui.StringValue("sample"))
	}
	field := f.state(m)
	var out []ui.FieldValue
	try := func(v ui.FieldValue) bool {
		if v.Equal(original) {
			return false
		}
		probe := *field
		probe.Value = v
		probe.Validate()
		if probe.HasErrors() {
			return false
		}
		out = append(out, v)
		return true
	}
	if field.Type == ui.FieldMultiSelect {
		for _, option := range field.Options {
			try(ui.StringsValue([]string{option.ID}))
		}
		return out
	}
	if len(field.Options) > 0 {
		for _, option := range field.Options {
			if !option.Disabled {
				try(ui.StringValue(option.ID))
			}
		}
		return out
	}
	candidates := slices.Clone(sweepText[f.id])
	if field.Type == ui.FieldKeyValues {
		candidates = append(candidates, "SAMPLE: value")
	}
	candidates = append(candidates, "de", "sample", "300", "12", "2", "0.5", `{"sample":true}`)
	if n, err := strconv.Atoi(original.String()); err == nil {
		candidates = append([]string{strconv.Itoa(n + 1), strconv.Itoa(n - 1)}, candidates...)
	}
	for _, candidate := range candidates {
		if try(ui.StringValue(candidate)) {
			break
		}
	}
	return out
}

// sweepText is text that a field accepts and the general candidates miss.
var sweepText = map[string][]string{
	"context-retention-tokens":           {"9000"},
	"compact-keep":                       {"9000"},
	"safety-command-rules":               {"sample command: destructive"},
	"network-proxy-address":              {"127.0.0.1:19"},
	"network-trusted-certificate-sha256": {sweepFingerprint},
	"network-trusted-certificate-host":   {"sample.example"},
	"network-client-certificate-host":    {"sample.example"},
	"other-session-folders":              {"Codex: C:\\sample\\sessions"},
}

var sweepFingerprint = strings.Repeat("ab", 32)

// sweepTogether are values that a page accepts only with others beside them.
var sweepTogether = map[string]map[string]string{
	"network-proxy-mode=custom":          {"network-proxy-address": "127.0.0.1:9"},
	"network-proxy-password":             {"network-proxy-user": "sample"},
	"network-trusted-certificate-host":   {"network-trusted-certificate-sha256": sweepFingerprint},
	"network-trusted-certificate-sha256": {"network-trusted-certificate-host": "sample.example"},
}

// sweepFollows are values that must change with another one: a model belongs
// to its account.
var sweepFollows = map[string]string{"Main Agent/connection": "Main Agent/model", "Errand/connection": "Errand/model"}

func sweepSet(m *settingspages.Model, f sweepField, value ui.FieldValue) []string {
	// A choice can replace the form, to show the rows that it needs.
	put := func(id string, value ui.FieldValue) { m.Categories()[f.page].Form.SetValue(id, value) }
	put(f.id, value)
	together := sweepTogether[f.id+"="+value.String()]
	if together == nil {
		together = sweepTogether[f.id]
	}
	var set []string
	for id, text := range together {
		put(id, ui.StringValue(text))
		set = append(set, f.name+"/"+id)
	}
	return set
}

func sweepSnapshot(m *settingspages.Model) map[string]string {
	out := map[string]string{}
	for _, f := range sweepFields(m) {
		out[f.String()] = f.state(m).Value.String()
	}
	return out
}

func sweepDrift(before, after map[string]string, except ...string) []string {
	var out []string
	for key, value := range before {
		if got, ok := after[key]; ok && !slices.Contains(except, key) && got != value {
			out = append(out, fmt.Sprintf("%s: %q became %q", key, value, got))
		}
	}
	slices.Sort(out)
	return out
}

func newSettingsSweep(t *testing.T) *settingsSweep {
	t.Cleanup(setTestHome(t, t.TempDir()))
	old := network.Current()
	t.Cleanup(func() { _ = network.ConfigureDefault(old) })
	agents := session.DefaultAgentsConfig()
	profile := agents.Profiles[agents.ActiveProfile]
	for _, role := range []string{"default", "errand"} { // suggestions need Errand
		profile.Categories[role] = session.CategoryConfig{AccountID: "key", Model: "sample-model"}
	}
	agents.Profiles[agents.ActiveProfile] = profile
	templates := provider.DefaultTemplates()
	if err := SaveFileConfig(FileConfig{Agents: &agents, Accounts: map[string]provider.Account{
		"key":    {ID: "key", Label: "Key", ProviderID: "openai", APIKey: "fixture", Connection: templates["openai"]},
		"signin": {ID: "signin", Label: "Sign-in", ProviderID: "chatgpt", APIKey: "fixture", Connection: templates["chatgpt"]},
	}}); err != nil {
		t.Fatal(err)
	}
	certificate, key := sweepCertificate(t)
	sweepText["network-client-certificate-file"], sweepText["network-client-key-file"] = []string{certificate}, []string{key}
	client := map[string]string{"network-client-certificate-file": certificate, "network-client-key-file": key, "network-client-certificate-host": "sample.example"}
	for id := range client {
		together := maps.Clone(client)
		delete(together, id)
		sweepTogether[id] = together
	}
	s := &settingsSweep{t: t, root: t.TempDir()}
	s.start()
	t.Cleanup(func() { s.stop() })
	return s
}

// sweepCertificate writes a client certificate: the page checks real files.
func sweepCertificate(t *testing.T) (certificate, key string) {
	t.Helper()
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, template, template, public, private)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := x509.MarshalPKCS8PrivateKey(private)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	certificate, key = filepath.Join(dir, "client.pem"), filepath.Join(dir, "client.key")
	for path, block := range map[string]*pem.Block{certificate: {Type: "CERTIFICATE", Bytes: der}, key: {Type: "PRIVATE KEY", Bytes: encoded}} {
		if err := os.WriteFile(path, pem.EncodeToMemory(block), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return certificate, key
}

// Every value on every Settings page must survive the way a person uses it:
// change it, let the page save it, open the page again. It must also go back,
// and it must not move any other value. A choice can add rows, such as the
// voices of an account; those rows get the same check.
//
// Each scope is a case of its own: with the race detector one takes minutes.
func TestEveryApplicationSettingSavesReopensAndGoesBack(t *testing.T) {
	settingsGoBack(t, setting.ScopeApplication)
}

func TestEveryWorkspaceSettingSavesReopensAndGoesBack(t *testing.T) {
	settingsGoBack(t, setting.ScopeWorkspace)
}

func settingsGoBack(t *testing.T, scope setting.Scope) {
	t.Helper()
	s := newSettingsSweep(t)
	tried, reached := 0, map[string]bool{}
	var check func(f sweepField, path string)
	check = func(f sweepField, path string) {
		start := s.open(scope)
		reached[f.String()] = true
		before := sweepSnapshot(start)
		values := sweepValues(s.open(scope), f)
		if len(values) == 0 {
			t.Errorf("%s%s was not tried: add a value that it accepts to sweepText", path, f)
		}
		for _, value := range values {
			tried++
			step := fmt.Sprintf("%s%s = %q", path, f, value)
			page := s.open(scope)
			expected := append(sweepSet(page, f, value), f.String(), sweepFollows[f.String()])
			if err := s.save(page); err != nil {
				t.Errorf("%s: %v", step, err)
				continue
			}
			again := s.open(scope)
			after := sweepSnapshot(again)
			want := value.String()
			if f.id == "network-proxy-password" {
				want = setting.StoredSecret // a page never gets the password back
			}
			if got, ok := after[f.String()]; !ok || got != want {
				t.Errorf("%s: the page shows %q when it opens again", step, got)
				continue
			}
			for _, drift := range sweepDrift(before, after, expected...) {
				t.Errorf("%s also changed %s", step, drift)
			}
			for _, row := range sweepFields(again) {
				if _, old := before[row.String()]; !old && !reached[row.String()] {
					check(row, step+" -> ")
				}
			}
			// Every row that this step set goes back, also a row
			// that only a file picker changes.
			back, form := s.open(scope), start.Categories()[f.page].Form
			for _, row := range back.Categories()[f.page].Form.Fields() {
				if old := form.Field(row.ID); old != nil && slices.Contains(expected, f.name+"/"+row.ID) {
					back.Categories()[f.page].Form.SetValue(row.ID, old.Value)
				}
			}
			if err := s.save(back); err != nil {
				t.Errorf("%s, then back: %v", step, err)
				continue
			}
			for _, drift := range sweepDrift(before, sweepSnapshot(s.open(scope))) {
				t.Errorf("%s does not go back: %s", step, drift)
			}
		}
	}
	for _, f := range sweepFields(s.open(scope)) {
		check(f, "")
	}
	if len(reached) < 150 {
		t.Errorf("the pages offered only %d values", len(reached))
	}
	t.Logf("%d fields, %d values", len(reached), tried)
}

// All values together must still be there after Crude stops and starts again.
func TestEverySettingSurvivesARestart(t *testing.T) {
	for _, scope := range []setting.Scope{setting.ScopeApplication, setting.ScopeWorkspace} {
		t.Run(string(scope), func(t *testing.T) {
			s := newSettingsSweep(t)
			for _, f := range sweepFields(s.open(scope)) {
				page := s.open(scope)
				if state := f.state(page); state == nil || state.Disabled {
					continue // an earlier choice replaced this row or put it out of use
				}
				values := sweepValues(page, f)
				if len(values) == 0 {
					continue
				}
				sweepSet(page, f, values[len(values)-1])
				if err := s.save(page); err != nil {
					t.Errorf("%s = %q: %v", f, values[len(values)-1], err)
				}
			}
			before := sweepSnapshot(s.open(scope))
			s.stop()
			s.start()
			after := sweepSnapshot(s.open(scope))
			for _, drift := range sweepDrift(before, after) {
				t.Errorf("a restart changed %s", drift)
			}
			for key := range before {
				if _, ok := after[key]; !ok {
					t.Errorf("a restart removed %s", key)
				}
			}
			t.Logf("%d values", len(before))
		})
	}
}

// A saved setting that no code reads is a control that does nothing: Sidebar
// width was one. Each stored value must be read somewhere other than the
// pages, the defaults, the config file and the agent's settings commands.
func TestEverySettingHasAReader(t *testing.T) {
	names := map[string]string{}
	seen := map[reflect.Type]bool{}
	var collect func(typ reflect.Type, path string)
	collect = func(typ reflect.Type, path string) {
		for typ.Kind() == reflect.Pointer || typ.Kind() == reflect.Slice || typ.Kind() == reflect.Map {
			typ = typ.Elem()
		}
		if typ.Kind() != reflect.Struct || seen[typ] || typ.PkgPath() != reflect.TypeFor[setting.App]().PkgPath() {
			return
		}
		seen[typ] = true
		for field := range typ.Fields() {
			if tag := field.Tag.Get("json"); field.IsExported() && tag != "-" {
				names[field.Name] = path + "." + field.Name
				collect(field.Type, path+"."+field.Name)
			}
		}
	}
	collect(reflect.TypeFor[setting.App](), "App")
	if len(names) < 100 {
		t.Fatalf("found only %d settings", len(names))
	}
	selector := regexp.MustCompile(`\.([A-Z]\w*)`)
	err := filepath.WalkDir("..", func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		path = filepath.ToSlash(path)
		if entry.IsDir() {
			switch path {
			case "../third_party", "../.git", "../.claude", "../tui/screens/settingspages":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") || strings.HasSuffix(path, "_gen.go") ||
			path == "../types/setting/settings.go" || path == "../app/config.go" || path == "../app/core_configuration.go" || strings.HasPrefix(path, "../core/control_settings") {
			return nil
		}
		source, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, match := range selector.FindAllSubmatch(source, -1) {
			delete(names, string(match[1]))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range names {
		t.Errorf("no code reads %s: the choice is saved and has no effect", path)
	}
}

// Category sweeps cannot see fields mounted only inside an agent tab. Exercise
// the actual controls, the preferences wire and both durable layers together.
func TestSettingsRoleTabsSurviveRestart(t *testing.T) {
	s := newSettingsSweep(t)
	roles := []struct {
		page settingspages.Page
		id   string
		read func(setting.App) string
	}{
		{settingspages.PageErrand, "errand", func(a setting.App) string { return a.Agents.Categories["errand"].Model }},
		{settingspages.PageMemory, "memory", func(a setting.App) string { return a.Memory.MemoryCategory.Model }},
		{settingspages.PageAutoReview, "auto-review", func(a setting.App) string { return a.Safety.AutoPermission.Model }},
	}
	open := func(scope setting.Scope, page settingspages.Page, role string) (*settingspages.Model, *ui.Form) {
		t.Helper()
		m := s.open(scope)
		m.SelectPage(page)
		th := theme.DefaultDark()
		body := settingspages.NewSurface(th, m)
		body.ShowAgentPage("role/"+role, "model")
		host := ui.NewHost(th, body)
		host.Resize(110, 32)
		host.Layout()
		form, ok := host.Component(body.ControlID(settingspages.AgentSettingsFormID)).(*ui.Form)
		if !ok || form.Bounds().Empty() || form.Field("model") == nil || form.Field("model").Bounds().Empty() || form.Field("model").FieldState().Disabled {
			t.Fatalf("%s/%s has no visible model picker", scope, page)
		}
		if len(m.Edits()) != 0 {
			t.Fatalf("%s/%s wrote values on open: %v", scope, page, m.Edits())
		}
		return m, form
	}
	scopes := []setting.Scope{setting.ScopeApplication, setting.ScopeWorkspace}
	for _, scope := range scopes {
		for _, role := range roles {
			m, form := open(scope, role.page, role.id)
			want := string(scope) + "-" + role.id
			form.SetValueForTest("connection", ui.StringValue("key"))
			form.SetValueForTest("model", ui.StringValue(want))
			if got := role.read(m.AppSettings()); got != want {
				t.Fatalf("%s draft %q, want %q", role.id, got, want)
			}
			if err := s.save(m); err != nil {
				t.Fatalf("%s: %v", want, err)
			}
		}
	}
	s.stop()
	s.start()
	for _, scope := range scopes {
		for _, role := range roles {
			m, form := open(scope, role.page, role.id)
			want := string(scope) + "-" + role.id
			if got := form.Field("model").FieldState().Value.String(); got != want || role.read(m.AppSettings()) != want {
				t.Fatalf("%s after restart: picker %q, setting %q", want, got, role.read(m.AppSettings()))
			}
		}
	}
	for i, role := range roles {
		m, _ := open(setting.ScopeWorkspace, role.page, role.id)
		reset, ok := m.PageResetEdits()
		if !ok {
			t.Fatalf("%s has no reset", role.id)
		}
		result := s.port.PreparePreferencesSave(setting.ScopeWorkspace, reset)()
		if result.Err != nil || result.RefreshErr != nil {
			t.Fatalf("reset %s: %v %v", role.id, result.Err, result.RefreshErr)
		}
		for j, other := range roles {
			want := setting.ScopeWorkspace
			if j <= i {
				want = setting.ScopeApplication
			}
			if got := other.read(s.port.LoadAppSettings()); got != string(want)+"-"+other.id {
				t.Fatalf("reset %s: %s now %q, want %s", role.id, other.id, got, want)
			}
		}
	}
}
