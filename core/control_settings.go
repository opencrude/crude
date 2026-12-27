package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"reflect"
	"strings"

	"crude/core/coreprotocol"
	"crude/types/control"
	"crude/types/setting"
	"crude/workspace"
)

type controlSettingsInput struct {
	Scope string          `json:"scope"`
	Path  string          `json:"path"`
	Value json.RawMessage `json:"value"`
}

// ControlSettingsAuthority is shared with gateway descriptor resolution. This
// conservative classification cannot be bypassed with case aliases, container
// writes, or a nested authority/secret field under an otherwise ordinary page.
func ControlSettingsAuthority(path string) bool {
	return control.SettingsAuthority(path)
}

// errandOwnsSetting permits this workspace's Errand to configure its language
// servers and terminal environment. Application settings and every other
// agent retain the human-only rule for these authority paths.
func (a *actor) errandOwnsSetting(caller control.Caller, scope, path string) bool {
	if scope != "workspace" || path == "lsp.ask_errand" || caller.Kind != control.AgentCaller || caller.AgentID == "" {
		return false
	}
	if !strings.HasPrefix(path, "lsp.") && path != "terminal.environment" && !strings.HasPrefix(path, "terminal.environment.") {
		return false
	}
	return workspace.SessionIsErrand(a.ws.SessionForAgent(caller.AgentID))
}

func (a *actor) prepareControlSettings(in control.Request, owner coreprotocol.Owner) (func(context.Context) control.Result, func(control.Result) control.Result, bool) {
	if in.CommandID == "settings.get" {
		return a.prepareSettingsRead(in, false)
	}
	var input controlSettingsInput
	if err := controlDecode(in.Input, &input); err != nil {
		return controlFailure(in, control.Invalid, err.Error())
	}
	request := coreprotocol.Request{ID: in.ID, Owner: owner, WorkspaceID: in.Target.WorkspaceID}
	prepare := func(method string, payload any) (func(context.Context) control.Result, func(control.Result) control.Result, bool) {
		request.Method = method
		request.Payload, _ = json.Marshal(payload)
		request.JSON = true
		run, apply, handled := a.prepareSettings(request)
		if !handled {
			run, apply, handled = a.prepareWorkspacePreferences(request)
		}
		if !handled {
			return nil, nil, false
		}
		var publish func(coreprotocol.Response) error
		if apply != nil {
			publish = func(result coreprotocol.Response) error { apply(result); return nil }
		}
		// The actor still publishes the complete typed response. A mutation
		// receipt reports only the changed field, never an oversized settings dump.
		work, finish, ok := wrapControlOperation(in, run, publish)
		return func(ctx context.Context) control.Result {
			out := work(ctx)
			if out.Fault == nil {
				out.Output = controlJSON(map[string]string{"scope": input.Scope, "path": input.Path})
			}
			return out
		}, finish, ok
	}
	if input.Scope != "application" && input.Scope != "workspace" && input.Scope != "session" {
		return controlFailure(in, control.Invalid, "scope must be application, workspace or session")
	}
	if input.Path == "" {
		return controlFailure(in, control.Invalid, "exact field path is required")
	}
	if input.Scope != "application" && strings.HasPrefix(input.Path, "voice.") {
		return controlFailure(in, control.Invalid, "Use application scope for voice settings.")
	}
	if ControlSettingsAuthority(input.Path) && !a.errandOwnsSetting(in.Caller, input.Scope, input.Path) {
		return controlFailure(in, control.Denied, "authority, secret and entity settings require a human-owned operation")
	}
	reset := in.CommandID == "settings.reset"
	if !reset && len(input.Value) == 0 {
		return controlFailure(in, control.Invalid, "value is required")
	}
	if reset && len(input.Value) != 0 {
		return controlFailure(in, control.Invalid, "reset does not accept a value")
	}
	if input.Scope == "session" {
		if in.Target.SessionID == "" {
			return controlFailure(in, control.Invalid, "exact session target is required")
		}
		if session := a.ws.SessionsByID[in.Target.SessionID]; session != nil && session.Incognito && (input.Path == "memory_enabled" || input.Path == "turn_logs" || input.Path == "value.TurnLogsEnabled") {
			return controlFailure(in, control.Denied, "Incognito keeps memory and turn logs off.")
		}
		backend := a.ws.BackendSession(in.Target.SessionID)
		if backend == nil {
			return controlFailure(in, control.Unavailable, "exact session is not open")
		}
		snap := backend.SettingsSnapshots()
		// Session settings use the actual DTO JSON names. Only model/account/
		// thinking/log fields belong to a session; IDE values are live inherited.
		if !controlSessionOwned(input.Path) {
			return controlFailure(in, control.Invalid, "field is not session-owned; use application/workspace scope")
		}
		// Private exact state, not the redacted read projection: replaying that
		// projection would clear write-only invocation credentials on save.
		value := coreprotocol.SessionSettingsDTO{Value: snap.Effective, MainAgent: snap.Effective.SessionMainAgent, Overrides: snap.Effective.SessionOverrides, MultiAgent: snap.Effective.SessionMultiAgent, CodeIntelligence: snap.Effective.SessionCodeIntelligence, MemoryEnabled: snap.Effective.SessionMemoryEnabled, MaxSubAgents: snap.Effective.SessionMaxSubAgents}
		value.TurnLogs = snap.Effective.SessionTurnLogs
		// The session persists exact role pins, not the effective display fields.
		value.Overrides = make(map[string]setting.Category, len(snap.Overrides)+1)
		maps.Copy(value.Overrides, snap.Overrides)
		path := input.Path
		if path == "value.TurnLogsEnabled" {
			path = "turn_logs"
			if reset {
				input.Value = json.RawMessage("null")
			} else {
				var text string
				if json.Unmarshal(input.Value, &text) != nil || text != "on" && text != "off" {
					return controlFailure(in, control.Invalid, "turn logs must be on or off")
				}
				input.Value, _ = json.Marshal(text == "on")
			}
		}
		role := "default"
		if value.MainAgent != "" {
			role = "root/" + value.MainAgent
		}
		if strings.HasPrefix(path, "value.Agents.Categories.") {
			parts := strings.Split(path, ".")
			role = parts[3]
			path = "overrides." + role + "." + strings.Join(parts[4:], ".")
		} else if path == "value.Model" || path == "value.account_id" || path == "value.ThinkingEffort" {
			path = "overrides." + role + "." + strings.TrimPrefix(path, "value.")
		}
		if strings.HasPrefix(path, "overrides.") {
			parts := strings.Split(path, ".")
			if len(parts) != 3 {
				return controlFailure(in, control.Invalid, "exact role field required")
			}
			role = parts[1]
			_, known := snap.Base.Agents.Categories[role]
			if name, profile := strings.CutPrefix(role, "profile/"); profile {
				_, known = snap.Base.Agents.AgentProfiles[name]
			}
			if !known && role != "root/"+value.MainAgent {
				return controlFailure(in, control.Invalid, "unknown session role")
			}
			if role == "root/" {
				return controlFailure(in, control.Invalid, "selected root agent required")
			}
			if _, ok := value.Overrides[role]; !ok {
				value.Overrides[role] = setting.Category{}
			}
			if reset {
				// Empty sparse pins inherit from the exact role/profile at the
				// next request boundary; copying default values pins the wrong root.
				raw, err := controlFieldJSON(setting.Category{}, parts[2])
				if err != nil {
					return controlFailure(in, control.Invalid, err.Error())
				}
				input.Value = raw
			}
		} else if reset {
			raw, err := controlFieldJSON(publicSession(snap.Base), path)
			if err != nil {
				return controlFailure(in, control.Invalid, err.Error())
			}
			input.Value = raw
		}
		if err := controlSetField(&value, path, input.Value); err != nil {
			return controlFailure(in, control.Invalid, err.Error())
		}
		if err := controlValidateField(value, path); err != nil {
			return controlFailure(in, control.Invalid, err.Error())
		}
		return prepare(coreprotocol.SessionSettingsSave, coreprotocol.SessionSettingsMutationRequest{SessionID: in.Target.SessionID, Edits: []setting.Edit{{Path: strings.Split(path, "."), After: input.Value}}})
	}
	app := a.ws.AppDefaults()
	before := app
	if input.Scope == "workspace" {
		before = a.ws.LoadAppSettings()
	}
	// Resolve exact JSON metadata, including absent omitempty leaves, before
	// touching the sparse overlay. No case-insensitive encoding/json aliases.
	field, err := controlField(reflect.ValueOf(&before).Elem(), strings.Split(input.Path, "."))
	if err != nil {
		return controlFailure(in, control.Invalid, err.Error())
	}
	if field.Kind() == reflect.Struct || (field.Kind() == reflect.Map && field.Type().Elem().Kind() == reflect.Struct) {
		return controlFailure(in, control.Invalid, "path must name an individual field, not a settings section")
	}
	if reset {
		base := app
		if input.Scope == "application" {
			base = setting.App{Editor: setting.DefaultEditor()}
			setting.ApplyAppDefaults(&base)
		}
		raw, err := controlFieldJSON(base, input.Path)
		if err != nil {
			return controlFailure(in, control.Invalid, err.Error())
		}
		input.Value = raw
	}
	// Detach maps/pointers: preparing a change must never mutate the live source.
	var after setting.App
	encoded, _ := json.Marshal(before)
	_ = json.Unmarshal(encoded, &after)
	if err := controlSetField(&after, input.Path, input.Value); err != nil {
		return controlFailure(in, control.Invalid, err.Error())
	}
	if err := controlValidatePreferences(after, input.Path); err != nil {
		return controlFailure(in, control.Invalid, err.Error())
	}
	if err := controlValidateField(after, input.Path); err != nil {
		return controlFailure(in, control.Invalid, err.Error())
	}
	if strings.HasSuffix(input.Path, ".account_id") {
		id, _ := controlFieldJSON(after, input.Path)
		var account string
		_ = json.Unmarshal(id, &account)
		if account != "" {
			if _, ok := a.ws.AllAccounts()[account]; !ok {
				return controlFailure(in, control.Invalid, "selected stored account is unavailable")
			}
		}
	}
	if input.Scope == "application" {
		// Entity containers remain server-owned and secrets are explicit Keep.
		return prepare(coreprotocol.ApplicationPreferencesSave, coreprotocol.ApplicationPreferencesRequest{Edits: []setting.Edit{{Path: strings.Split(input.Path, "."), After: input.Value}}, ProxyURL: coreprotocol.SecretString{Keep: true}})
	}
	// Patch only the selected sparse leaf, preserving explicit false and all
	// neighboring overrides. Reset removes exactly this leaf, not its section.
	edit := setting.Edit{Path: strings.Split(input.Path, "."), After: input.Value}
	if reset {
		edit.After = nil
	}
	return prepare(coreprotocol.WorkspaceOverridesSet, coreprotocol.WorkspacePreferencesRequest{Edits: []setting.Edit{edit}})
}

func controlDecode(raw []byte, value any) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(value); err != nil {
		return err
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return errors.New("expected exactly one JSON value")
	}
	return nil
}

// Reflection is restricted to struct JSON metadata and typed values, never
// reflected methods or arbitrary workspace calls.
func controlField(v reflect.Value, parts []string) (reflect.Value, error) {
	if len(parts) == 0 {
		return v, nil
	}
	for v.Kind() == reflect.Pointer {
		if v.IsNil() {
			v = reflect.New(v.Type().Elem()).Elem()
		} else {
			v = v.Elem()
		}
	}
	if v.Kind() == reflect.Map && v.Type().Key().Kind() == reflect.String {
		entry := v.MapIndex(reflect.ValueOf(parts[0]).Convert(v.Type().Key()))
		if !entry.IsValid() {
			// Map keys are data, not struct fields. Inspect a missing entry's
			// declared type so a sparse preference can configure a new key.
			entry = reflect.New(v.Type().Elem()).Elem()
		}
		return controlField(entry, parts[1:])
	}
	if v.Kind() != reflect.Struct {
		return reflect.Value{}, errors.New("path must name an exact struct JSON field")
	}
	t := v.Type()
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if name == "-" || f.PkgPath != "" {
			continue
		}
		if name == "" {
			name = f.Name
		}
		if name == parts[0] {
			return controlField(v.Field(i), parts[1:])
		}
	}
	return reflect.Value{}, fmt.Errorf("unknown settings field %q", parts[0])
}

func controlFieldJSON(value any, path string) (json.RawMessage, error) {
	v, err := controlField(reflect.ValueOf(value), strings.Split(path, "."))
	if err != nil {
		return nil, err
	}
	return json.Marshal(v.Interface())
}

func controlSetField(value any, path string, raw json.RawMessage) error {
	v, err := controlField(reflect.ValueOf(value), strings.Split(path, "."))
	if err != nil {
		return err
	}
	next := reflect.New(v.Type())
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) && v.Kind() != reflect.Pointer && v.Kind() != reflect.Map && v.Kind() != reflect.Slice {
		return errors.New("null is not valid for this field")
	}
	if err = controlDecode(raw, next.Interface()); err != nil {
		return err
	}
	var object any
	if err = json.Unmarshal(raw, &object); err != nil {
		return err
	}
	if err = controlExactJSONKeys(v.Type(), object); err != nil {
		return err
	}
	return setting.ApplyEdits(value, []setting.Edit{{Path: strings.Split(path, "."), After: raw}})
}

func controlExactJSONKeys(t reflect.Type, value any) error {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if object, ok := value.(map[string]any); ok {
		for key, child := range object {
			if t.Kind() == reflect.Map {
				if err := controlExactJSONKeys(t.Elem(), child); err != nil {
					return err
				}
				continue
			}
			if t.Kind() != reflect.Struct {
				return nil
			}
			matched := false
			for f := range t.Fields() {
				name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
				if name == "" {
					name = f.Name
				}
				if name == key && name != "-" && f.PkgPath == "" {
					matched = true
					if err := controlExactJSONKeys(f.Type, child); err != nil {
						return err
					}
					break
				}
			}
			if !matched {
				return fmt.Errorf("unknown exact JSON field %q", key)
			}
		}
	}
	if array, ok := value.([]any); ok && (t.Kind() == reflect.Slice || t.Kind() == reflect.Array) {
		for _, child := range array {
			if err := controlExactJSONKeys(t.Elem(), child); err != nil {
				return err
			}
		}
	}
	return nil
}

func controlValidatePreferences(value setting.App, path string) error {
	if strings.HasPrefix(path, "voice.") {
		v := value.Voice
		switch path {
		case "voice.engine":
			if v.Engine != "" && v.Engine != setting.VoiceEngineRealtime && v.Engine != setting.VoiceEngineRelay {
				return errors.New("use realtime, relay or reset for Automatic")
			}
		case "voice.turns":
			if v.Turns != "" && v.Turns != setting.VoiceTurnsHandsFree && v.Turns != setting.VoiceTurnsPushToTalk {
				return errors.New("use hands-free or push-to-talk")
			}
		case "voice.agents":
			if v.Agents != "" && v.Agents != setting.VoiceAgentsSpeak && v.Agents != setting.VoiceAgentsOff {
				return errors.New("use speak, off or reset to let agents speak and listen")
			}
		case "voice.language":
			if v.Language != "" && (len(v.Language) != 2 || v.Language[0] < 'a' || v.Language[0] > 'z' || v.Language[1] < 'a' || v.Language[1] > 'z') {
				return errors.New("use a two-letter language code such as en")
			}
		}
		if strings.HasSuffix(path, ".speed") && (v.Speech.Speed < 0 || v.Conversation.Speed < 0) {
			return errors.New("use a positive speaking speed or reset for Automatic")
		}
	}
	if path == "editor" || strings.HasPrefix(path, "editor.") {
		if value.Editor.TabSize < 0 || value.Editor.TabSize > 16 {
			return errors.New("tab_size must be 0..16")
		}
		if value.Editor.AutoSaveDelay != 0 && (value.Editor.AutoSaveDelay < 250 || value.Editor.AutoSaveDelay > 60000) {
			return errors.New("auto_save_delay must be 250..60000 ms")
		}
		switch value.Editor.AutoSave {
		case "", setting.AutoSaveOff, setting.AutoSaveAfterDelay, setting.AutoSaveEditorFocusChange, setting.AutoSaveTerminalFocusLoss:
		default:
			return errors.New("unknown auto_save mode")
		}
	}
	if path == "lsp" || strings.HasPrefix(path, "lsp.") {
		return value.LSP.Validate()
	}
	if path == "terminal.scrollback_lines" && value.Terminal.ScrollbackLines != 0 && (value.Terminal.ScrollbackLines < 100 || value.Terminal.ScrollbackLines > 10000) {
		return errors.New("scrollback_lines must be 100..10000")
	}
	return nil
}
