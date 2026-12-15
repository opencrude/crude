package viewmodel

import (
	"path/filepath"
	"strings"
	"testing"

	"crude/types/conversation"

	tea "charm.land/bubbletea/v2"

	"crude/agent/sessiondb"
	"crude/tui/ui"
	"crude/workspace"
)

func newAttachmentTestApp(t *testing.T) (*App, sessiondb.Reference) {
	t.Helper()
	app := newFullTestApp(t)
	app.ActiveSession = workspace.NewSession("attach-session", t.TempDir(), nil, stubLogger{})
	app.composer.input.SetReferenceStore(app.ActiveSession.RefStore)
	ref, err := app.ActiveSession.RefStore.CreateReference(sessiondb.CreateRequest{
		Kind:     sessiondb.KindSelectedFile,
		Title:    "notes.txt",
		FilePath: filepath.Join(t.TempDir(), "notes.txt"),
	})
	if err != nil {
		t.Fatal(err)
	}
	return app, ref
}

// TestBuildAttachmentContextMenu checks that an exact source and a stored
// snapshot each advertise one native destination. Plain text keeps its menu.
func TestBuildAttachmentContextMenu(t *testing.T) {
	for _, named := range []bool{false, true} {
		app, ref := newAttachmentTestApp(t)
		native, absent := "Preview in Crude", "Open in editor"
		if named {
			var err error
			ref, err = app.RefStore().CreateReference(sessiondb.CreateRequest{Kind: ref.Kind, Title: ref.Title,
				FilePath: ref.FilePath, SourcePath: filepath.Join(t.TempDir(), "notes.txt")})
			if err != nil {
				t.Fatal(err)
			}
			native, absent = absent, native
		}
		app.composer.input.SetInput("see " + ref.DisplayName() + " now")
		ranges := app.composer.input.RefRanges()
		if len(ranges) != 1 {
			t.Fatalf("ranges = %+v, want exactly the chip", ranges)
		}
		st := app.buildAttachmentContextMenu(ranges[0])
		if st == nil {
			t.Fatal("attachment menu missing")
		}
		labels := map[string]int{}
		for _, sec := range st.Sections {
			for _, item := range sec.Items {
				labels[item.Label]++
			}
		}
		for _, want := range []string{"Open", "Rename", "Remove", "Open in"} {
			if labels[want] != 1 {
				t.Fatalf("want one %q action: %v", want, labels)
			}
		}
		destinations := menuItem(t, st, "Open in").Submenu
		for _, want := range []string{native, "Open with default app", "Show in file manager"} {
			menuItem(t, destinations, want)
		}
		if _, ok := contextMenuItem(destinations, absent); ok {
			t.Fatalf("an attachment must not offer a second native destination: %v", labels)
		}
		app.composer.rect = rectForInputMenu()
		if _, ok := app.refRangeAtMouse(tea.Mouse{X: 90, Y: 1}); ok {
			t.Fatal("plain draft position resolved to a chip")
		}
	}
}

// Detaching must not break references already owned by sent messages.
func TestRemoveAttachmentStripsTokenAndPreservesRef(t *testing.T) {
	app, ref := newAttachmentTestApp(t)
	app.composer.input.SetInput("keep " + ref.DisplayName() + " tail")
	ranges := app.composer.input.RefRanges()
	if len(ranges) != 1 {
		t.Fatalf("ranges = %+v", ranges)
	}

	app.removeAttachment(ranges[0])
	if got := app.composer.input.Value(); got != "keep  tail" {
		t.Fatalf("draft after removal = %q", got)
	}
	deleted, ok := app.ActiveSession.RefStore.Reference(ref.ID)
	if !ok || !deleted.Active() {
		t.Fatal("draft removal deleted a retained reference")
	}
	if ids := app.composer.input.ReferencedIDs(); len(ids) != 0 {
		t.Fatalf("stale referenced IDs after removal: %v", ids)
	}
}

func TestAttachmentRenameKeepsBothChipsAndLeavesMatchingProse(t *testing.T) {
	app, ref := newAttachmentTestApp(t)
	if _, err := app.RefStore().CreateReference(sessiondb.CreateRequest{Kind: sessiondb.KindPastedText,
		Label: "[release notes]", Content: "another capture"}); err != nil {
		t.Fatal(err)
	}
	app.composer.input.InsertReference(ref)
	app.composer.input.InsertText(" plus ")
	app.composer.input.InsertReference(ref)
	app.composer.input.InsertText(" and literal [notes.txt]")
	app.startAttachmentRename(ref.ID, ref.Caption())
	app.TextPrompt.Edit.SetValue(" ")
	_, invalid := app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if invalid != nil || app.TextPrompt == nil || app.TextPrompt.Error != "Enter a name." {
		t.Fatal("an empty name did not keep Rename open with a useful message")
	}
	app.TextPrompt.Edit.SetValue("release notes")
	_, command := app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if current, _ := app.RefStore().Reference(ref.ID); command == nil || current.Label != "[notes.txt]" {
		t.Fatal("rename did not prepare a command without changing storage on Update")
	}
	runAppCommand(t, app, command)
	want := "[release notes 1] plus [release notes 1] and literal [notes.txt]"
	if got := app.composer.input.Value(); got != want {
		t.Fatalf("draft after rename = %q, want %q", got, want)
	}
	if spans := app.composer.input.ReferenceTargets(); len(spans) != 2 ||
		spans[0].ReferenceID != ref.ID || spans[1].ReferenceID != ref.ID {
		t.Fatalf("rename did not preserve the two authored spans: %+v", spans)
	}
	if chips := app.composer.input.ReferenceChips(120); len(chips) != 1 || chips[0].Label != "release notes 1" {
		t.Fatalf("chip caption disagrees with the renamed inline token: %+v", chips)
	}
}

func TestReferenceLabelsSnapshotActiveAttachments(t *testing.T) {
	app, ref := newAttachmentTestApp(t)
	labels := app.referenceLabels([]string{"missing", ref.ID, ref.ID})
	if len(labels) != 1 || labels[0] != ref.DisplayName() {
		t.Fatalf("reference labels = %v", labels)
	}
}

func TestSubmitInputCarriesReferenceLabelsIntoLiveConversation(t *testing.T) {
	app, ref := newAttachmentTestApp(t)
	agentID := addBackendTestOrchestrator(t, app)

	runAppCommand(t, app, app.submitInput(agentID, ref.DisplayName()+" review this", []string{ref.ID}))

	node := app.ws.AgentMgr().Node(agentID)
	if node == nil || node.State == nil {
		t.Fatal("attachment agent missing")
	}
	messages := node.State.Messages.Messages()
	if len(messages) != 2 || len(messages[0].ReferenceLabels) != 1 ||
		messages[0].ReferenceLabels[0] != ref.DisplayName() ||
		messages[1].Role != conversation.RoleStatus {
		t.Fatalf("live message reference labels = %+v", messages)
	}
}

func rectForInputMenu() ui.Rect { return ui.Rect{X: 0, Y: 0, W: 100, H: 4} }

// The chat input's menu also manages the draft's attachments and prompt:
// Attach file shows its shortcut, Clear attachments counts and removes only
// the chips, and Select all selects the whole draft.
func TestInputMenuManagesAttachmentsAndPrompt(t *testing.T) {
	app, ref := newAttachmentTestApp(t)
	app.composer.input.SetInput("keep " + ref.DisplayName() + " tail")
	menu := app.buildInputContextMenu(tea.Mouse{X: -1, Y: -1})
	var sections []string
	for _, section := range menu.Sections {
		sections = append(sections, section.SectionLabel)
	}
	if strings.Join(sections, ",") != "Clipboard,Attachments,Prompt" {
		t.Fatalf("input menu sections = %q", sections)
	}
	if attach := menuItem(t, menu, "Attach file"); attach.Detail != ui.FormatShortcut(app.actionRegistry.HintFor("file.attach")) || attach.Detail != "Ctrl+P" {
		t.Fatalf("Attach file shortcut = %q", attach.Detail)
	}
	for _, label := range []string{"Prompt history", "Compose prompt", "Clear input"} {
		menuItem(t, menu, label)
	}
	clear := menuItem(t, menu, "Clear attachments")
	if clear.Disabled || clear.Detail != "1" {
		t.Fatalf("Clear attachments = %+v", clear)
	}
	activateMenuItem(t, menu, "Select all")
	if start, end := app.composer.input.InputSelectionRange(); start != 0 || end != len([]rune(app.composer.input.Value())) {
		t.Fatalf("Select all selected %d..%d", start, end)
	}
	app.composer.input.ClearInputSelection()
	activateMenuItem(t, menu, "Clear attachments")
	if got := app.composer.input.Value(); got != "keep  tail" || len(app.composer.input.RefRanges()) != 0 {
		t.Fatalf("draft after Clear attachments = %q, %d chips", got, len(app.composer.input.RefRanges()))
	}
	if retained, ok := app.ActiveSession.RefStore.Reference(ref.ID); !ok || !retained.Active() {
		t.Fatal("clearing the draft deleted a retained reference")
	}
	if again := menuItem(t, app.buildInputContextMenu(tea.Mouse{X: -1, Y: -1}), "Clear attachments"); !again.Disabled || again.Detail != "" {
		t.Fatalf("Clear attachments without chips = %+v", again)
	}
}
