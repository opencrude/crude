package app

import (
	"encoding/json"
	"testing"

	"crude/types/setting"
)

// Settings › Agents › Messages during work is stored once and reaches every session;
// Auto is stored as absent.
func TestAgentWorkMessagesEditPersistsAndReachesSessions(t *testing.T) {
	current := FileConfig{}
	desired := FileConfigToAppSettings(current)
	desired.Agents.WorkMessages = setting.WorkMessagesOff
	if err := applyPreferenceEdits(&current, desired, []setting.Edit{{Path: []string{"agents", "work_messages"}, After: json.RawMessage(`"off"`)}}); err != nil {
		t.Fatal(err)
	}
	if got := FileConfigToAppSettings(current).Agents.WorkMessages; got != setting.WorkMessagesOff {
		t.Fatalf("application settings choice = %q", got)
	}
	if got := FileConfigToSession(current).Agents.WorkMessages; got != setting.WorkMessagesOff {
		t.Fatalf("session choice = %q", got)
	}
	raw, _ := json.Marshal(current)
	reloaded := FileConfig{}
	if err := json.Unmarshal(raw, &reloaded); err != nil || FileConfigToSession(reloaded).Agents.WorkMessages != setting.WorkMessagesOff {
		t.Fatalf("reloaded choice = %+v, %v", reloaded.Agents, err)
	}
	desired.Agents.WorkMessages = ""
	if err := applyPreferenceEdits(&current, desired, []setting.Edit{{Path: []string{"agents", "work_messages"}}}); err != nil {
		t.Fatal(err)
	}
	if got := FileConfigToSession(current).Agents.WorkMessages; got != "" {
		t.Fatalf("Auto stored as %q; want absent", got)
	}
}
