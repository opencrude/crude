package input

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
)

func agentComposer() Model {
	model := NewModel(theme.DefaultDark())
	model.SetAgentCommands("Claude Code", []CmdInfo{
		{Name: "review", Desc: "Review a pull request", Hint: "[pr number]"},
		{Name: "init", Desc: "Write a guide for this project"},
		{Name: "compact", Desc: "The agent's own command with a name of Crude"},
	})
	return model
}

func pressEnter(t *testing.T, model Model, thinking, blocking bool) (Model, Event) {
	t.Helper()
	model.LayoutShell(72, model.ShellHeight(72))
	updated, _, event := model.Update(tea.KeyPressMsg{Code: tea.KeyEnter}, thinking, blocking)
	return updated, event
}

// The list has Crude's commands first and then a group with the commands of
// the agent. A name that Crude uses stays Crude's.
func TestAgentCommandsFollowCrudesOwn(t *testing.T) {
	model := typeInto(t, agentComposer(), "/")
	items := model.slashList.Items()
	header := -1
	for i, item := range items {
		if item.Header {
			header = i
		}
	}
	if header != len(availableCmds) || items[header].Label != "Claude Code" || len(items) != header+3 {
		t.Fatalf("header at %d of %d", header, len(items))
	}
	if items[header+1].ID != "review" || items[header+1].Detail != "Review a pull request (pr number)" || items[header+2].ID != "init" {
		t.Fatalf("rows %+v", items[header+1:])
	}
	model = typeInto(t, model, "ini")
	if item, _ := model.slashList.Selected(); item.ID != "init" || item.Detail != "Claude Code: Write a guide for this project" {
		t.Fatalf("selected %+v", item)
	}
	model.SetAgentCommands("", nil)
	// Crude's own commands can still match the text by their description,
	// as "ini" matches "administrator". Only the agent's command must go.
	for _, command := range model.SlashFiltered() {
		if command.Name == "init" || command.Label == "Claude Code" {
			t.Fatalf("the command of another agent stays in the list: %+v", model.SlashFiltered())
		}
	}
}

// A command without text goes to the agent at once, as a message, by the
// keyboard and by touch. A command that takes text waits for the text.
func TestAgentCommandIsAMessage(t *testing.T) {
	model, event := pressEnter(t, typeInto(t, agentComposer(), "/ini"), false, false)
	submit, ok := event.(SubmitEvent)
	if !ok || submit.Text != "/init" || submit.DraftRevision != model.DraftRevision() || model.Value() != "/init" {
		t.Fatalf("event %#v draft %q", event, model.Value())
	}
	if _, event = pressEnter(t, typeInto(t, agentComposer(), "/ini"), true, false); event.(SteeringSubmitEvent).Text != "/init" {
		t.Fatalf("while the agent works: %#v", event)
	}
	if _, event = pressEnter(t, typeInto(t, agentComposer(), "/ini"), false, true); event != (SubmitHeldEvent{}) {
		t.Fatalf("while a question waits: %#v", event)
	}

	model = typeInto(t, agentComposer(), "/ini")
	model.LayoutShell(40, model.ShellHeight(40))
	bounds := model.slashList.Bounds()
	result := model.HandleShell(ui.EventContext{LocalX: bounds.X + 1, LocalY: bounds.Y}, ui.MouseClickEvent(tea.MouseClickMsg{Button: tea.MouseLeft}))
	if result.Action == nil || result.Action.ID != ActionSlashCommand {
		t.Fatalf("touch action %#v", result.Action)
	}
	if submit, ok = result.Action.Payload.(SubmitEvent); !ok || submit.Text != "/init" || submit.DraftRevision != model.DraftRevision() {
		t.Fatalf("touch event %#v", result.Action.Payload)
	}

	model, event = pressEnter(t, typeInto(t, agentComposer(), "/rev"), false, false)
	if event != nil || model.Value() != "/review " || model.SlashActive() {
		t.Fatalf("event %#v draft %q", event, model.Value())
	}
	model = typeInto(t, model, "42")
	if _, event = pressEnter(t, model, false, false); event.(SubmitEvent).Text != "/review 42" {
		t.Fatalf("event %#v", event)
	}
}

// An agent reads a command only at the start of a message, so the list shows
// its commands only there.
func TestAgentCommandsOnlyAtTheStart(t *testing.T) {
	model := typeInto(t, agentComposer(), "look at /init")
	for _, command := range model.SlashFiltered() {
		if model.SlashActive() && command.Name == "init" {
			t.Fatal("the list offers a command that the agent cannot read")
		}
	}
	model = agentComposer()
	model.SetInput(" the new parser")
	model.input.SetCursorFlat(0)
	model = typeInto(t, model, "/rev")
	model, event := pressEnter(t, model, false, false)
	if event != nil || model.Value() != "/review the new parser" {
		t.Fatalf("event %#v draft %q", event, model.Value())
	}
}

// The group fits a phone: each row keeps its command name.
func TestAgentCommandsOnAPhone(t *testing.T) {
	model := agentComposer()
	model.SetPhoneComposer(true)
	model = typeInto(t, model, "/")
	height := model.ShellHeight(38)
	model.LayoutShell(38, height)
	for range availableCmds {
		model, _, _ = model.Update(tea.KeyPressMsg{Code: tea.KeyDown}, false, false)
	}
	model.LayoutShell(38, height)
	buf := surface.NewCellBuffer(38, height)
	model.PaintShell(buf, 0, 0, 38, height, ui.PaintContext{Focused: true})
	if text := composerRows(buf); !strings.Contains(text, "Claude Code") || !strings.Contains(text, "review") {
		t.Fatalf("phone list:\n%s", text)
	}
}
