package input

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/agent/sessiondb"
	"crude/tui/theme"
	captypes "crude/types/capability"
)

func TestComposerMentionReplacesExactTokenAndUndo(t *testing.T) {
	m := NewModel(theme.DefaultDark())
	skill := captypes.Entry{Kind: captypes.KindSkill, ID: "skill-review", Name: "review", Origin: captypes.ScopeWorkspace,
		Installed: true, MentionRevision: strings.Repeat("a", 64)}
	server := captypes.Entry{Kind: captypes.KindMCP, ID: "mcp-review", Name: "review", Origin: captypes.ScopeApplication,
		Installed: true, MentionRevision: strings.Repeat("b", 64)}
	request, err := sessiondb.NewCapabilityMention(server.MentionTarget(), server.Name)
	if err != nil {
		t.Fatal(err)
	}
	ref := sessiondb.Reference{ID: "mention", Kind: request.Kind, Label: request.Label, Title: request.Title, Content: request.Content}
	m.SetReferenceStore(&pasteReferenceStore{references: []sessiondb.Reference{ref}})
	m.SetMentionCatalog([]captypes.Entry{skill, server}, nil, true)
	m.SetReferenceDraft("Use  here", nil)
	m.SetCursorFlat(len("Use "))
	m = typeInto(t, m, "@rev")
	m.LayoutShell(80, 7)
	if !m.MentionActive() || m.Value() != "Use @rev here" || m.mention.list.Bounds().Y >= m.input.Bounds().Y {
		t.Fatalf("the mention menu is not above the current draft: %q", m.Value())
	}
	m, _, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyDown}, false, false)
	m, _, event := m.Update(tea.KeyPressMsg{Code: tea.KeyTab}, false, false)
	selection, ok := event.(MentionSelection)
	if !ok || selection.Entry.ID != server.ID || !m.CompleteMention(selection, ref) {
		t.Fatalf("same-name server was not selected: %#v", event)
	}
	if m.Value() != "Use [review · MCP] here" || len(m.ReferenceTargets()) != 1 || m.MentionActive() {
		t.Fatalf("the selection changed surrounding text or lost its chip: %q %+v", m.Value(), m.ReferenceTargets())
	}
	m, _, event = m.Update(tea.KeyPressMsg{Code: 'z', Mod: tea.ModCtrl}, false, false)
	if event != nil || m.Value() != "Use @rev here" || len(m.ReferenceTargets()) != 0 || m.MentionActive() {
		t.Fatalf("undo did not restore the typed token in one edit: %q %+v", m.Value(), m.ReferenceTargets())
	}
	m.SetInput("Ordinary text " + ref.DisplayName())
	if len(m.ReferenceTargets()) != 0 {
		t.Fatal("a plain capability caption acquired an attachment")
	}
}

func TestComposerMentionLiteralAndDismissal(t *testing.T) {
	m := NewModel(theme.DefaultDark())
	m.SetMentionCatalog(nil, nil, true)
	m = typeInto(t, m, "hello@example.com")
	if m.MentionActive() {
		t.Fatal("email opened the mention list")
	}
	m.ClearDraft()
	m, _, _ = m.Update(tea.PasteMsg{Content: "@review"}, false, false)
	if m.MentionActive() || m.Value() != "@review" {
		t.Fatal("paste opened the mention list")
	}
	m.ClearDraft()
	m = typeInto(t, m, "@no-match")
	m.LayoutShell(40, 4)
	if !m.MentionActive() {
		t.Fatal("typing @ did not open an empty list")
	}
	m, _, event := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter}, false, false)
	if event != nil || !m.MentionActive() || m.Value() != "@no-match" {
		t.Fatalf("Enter submitted through an empty list: %#v", event)
	}
	m, _, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEsc}, false, false)
	m = typeInto(t, m, "es")
	if m.MentionActive() || m.Value() != "@no-matches" {
		t.Fatal("Escape changed the token or ordinary typing reopened the list")
	}
}

func TestComposerMentionRejectsAnOldSelectionAfterAnEdit(t *testing.T) {
	m := NewModel(theme.DefaultDark())
	entry := captypes.Entry{Kind: captypes.KindSkill, ID: "review", Name: "review",
		Installed: true, Origin: captypes.ScopeApplication, MentionRevision: strings.Repeat("c", 64)}
	m.SetMentionCatalog([]captypes.Entry{entry}, nil, true)
	m = typeInto(t, m, "@rev")
	m.LayoutShell(80, 8)
	m, _, event := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter}, false, false)
	selection, ok := event.(MentionSelection)
	if !ok {
		t.Fatal("Enter did not select a mention")
	}
	m.ClearDraft()
	m = typeInto(t, m, "@rev")
	ref := sessiondb.Reference{ID: "old-selection", Kind: sessiondb.KindSkillMention, Label: "[review · Skill]"}
	if m.CompleteMention(selection, ref) || m.Value() != "@rev" || len(m.ReferenceTargets()) != 0 || !m.MentionActive() {
		t.Fatal("an earlier request changed a new token with the same text")
	}
}
