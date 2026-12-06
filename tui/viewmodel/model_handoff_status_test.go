package viewmodel

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

// The painted shell names a model-change checkpoint: the strip says Errand is
// preparing the context while it runs, and the settled transcript row names
// the trigger and the writer.
func TestModelHandoffShowsErrandPreparationAndSettledRow(t *testing.T) {
	app := newFullTestApp(t)
	wsOf(app).Logger = stubLogger{}
	id := addBackendTestOrchestrator(t, app)
	app.Update(tea.WindowSizeMsg{Width: 160, Height: 40})
	data := map[string]any{
		"request_id": "handoff-1", "trigger": "model_change", "role": "root",
		"model_id": "errand/model", "writer": "errand", "stage": 1, "completed_stages": 0,
		"stage_count": 4, "stage_label": "Distilling work", "before_tokens": 41000,
	}
	send := func(kind string, data any) {
		_, command := app.Update(AgentMsg{AgentID: id, Type: kind, Data: data})
		runAppCommand(t, app, command)
	}
	strip := func() string {
		app.View()
		return shellBufferRow(app, app.chat.rect.Y+app.chat.rect.H-1)
	}
	send("context_compaction_started", data)
	if got := strip(); !strings.Contains(got, "Preparing context with Errand") {
		t.Fatalf("handoff strip = %q", got)
	}
	data["stage"], data["completed_stages"], data["after_tokens"] = 4, 4, 9000
	send("context_compacted", data)
	app.View()
	var transcript strings.Builder
	for y := app.chat.rect.Y; y < app.chat.rect.Y+app.chat.rect.H; y++ {
		transcript.WriteString(shellBufferRow(app, y))
		transcript.WriteString("\n")
	}
	if got := transcript.String(); !strings.Contains(got, "Model change") || !strings.Contains(got, "Errand") || !strings.Contains(got, "ready for the new model") {
		t.Fatalf("settled handoff row is not named:\n%s", got)
	}
}
