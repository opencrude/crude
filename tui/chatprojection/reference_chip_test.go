package chatprojection

import (
	"strings"
	"testing"

	"crude/tui/cell"
	"crude/tui/ui"
	"crude/types/conversation"
)

func TestRenderUserMessageStylesReferenceLabel(t *testing.T) {
	const label = "[Pasted IMG1]"
	message := conversation.ChatMessage{
		Role:            conversation.RoleUser,
		Content:         label + " what is this?",
		ReferenceLabels: []string{label},
	}
	rendered := renderUserMessage(message, renderContext{contentWidth: 80}, true)
	if len(rendered.native) != 1 {
		t.Fatalf("native rows = %+v", rendered.native)
	}
	assertReferenceChipSpans(t, rendered.native[0], label)
}

func TestRenderUserMessageInfersLegacyReferenceLabel(t *testing.T) {
	const label = "[Pasted Text File3]"
	message := conversation.ChatMessage{Role: conversation.RoleUser, Content: "review " + label}
	rendered := renderUserMessage(message, renderContext{contentWidth: 80}, true)
	if len(rendered.native) != 1 {
		t.Fatalf("native rows = %+v", rendered.native)
	}
	assertReferenceChipSpans(t, rendered.native[0], label)
}

func TestRenderPendingSteeringUsesCanonicalActivityDot(t *testing.T) {
	message := conversation.ChatMessage{Role: conversation.RoleUser, Content: "include tests", PendingSteering: true}
	for _, spinFrame := range []int{0, ui.ActivityBlinkPhaseMillis} {
		ctx := renderContext{contentWidth: 80, innerW: 80, spinFrame: spinFrame}
		for body, rendered := range map[string]messageLines{
			message.Content: renderUserMessage(message, ctx, true),
			"/compact":      renderLifecycleMessage(conversation.ChatMessage{Role: conversation.RoleStatus, LifecyclePhase: conversation.CompactionQueued}, ctx),
		} {
			want := "│ " + ui.ActivityDot(spinFrame) + " " + body + " · Waiting"
			if !rendered.frameSensitive || len(rendered.native) != 1 || rendered.native[0].PlainText() != want {
				t.Fatalf("waiting row = %q, want %q", rendered.lines, want)
			}
		}
	}
}

func TestRenderAssignmentIdentifiesMainAgentAndKeepsPrompt(t *testing.T) {
	message := conversation.ChatMessage{
		Role: conversation.RoleAssignment, Content: "# Assignment\n- Description: inspect lifecycle",
	}
	rendered := renderAssignmentMessage(message, renderContext{contentWidth: 80, innerW: 80}, false)
	plain := strings.Join(rendered.lines, "\n")
	if !strings.Contains(plain, "Main Agent Assignment") || !strings.Contains(plain, "inspect lifecycle") {
		t.Fatalf("assignment render = %q", plain)
	}
	if messageParty(conversation.RoleAssignment) == messageParty(conversation.RoleAssistant) {
		t.Fatal("assignment incorrectly suppresses the sub-agent's own response header")
	}
}

func TestStyleReferenceLabelAcrossExistingSpans(t *testing.T) {
	const label = "[Pasted IMG1]"
	line := PaintLine{Spans: []RowSpan{
		{Text: "before [Pasted", Role: ui.ColorFg},
		{Text: " IMG1] after", Role: ui.ColorMuted, Attr: cell.AttrItalic},
	}}
	styled := styleReferenceLabels(line, []string{label})
	if styled.PlainText() != line.PlainText() {
		t.Fatalf("styling changed text: %q", styled.PlainText())
	}
	assertReferenceChipSpans(t, styled, label)
}

func assertReferenceChipSpans(t *testing.T, line PaintLine, label string) {
	t.Helper()
	var chip strings.Builder
	for _, span := range line.Spans {
		if !span.BgSet || span.BgRole != ui.ColorSelection {
			continue
		}
		if span.Role != ui.ColorAccent2 || span.Attr&cell.AttrBold == 0 {
			t.Fatalf("chip span has wrong style: %+v", span)
		}
		chip.WriteString(span.Text)
	}
	if chip.String() != label {
		t.Fatalf("styled chip = %q, want %q; spans=%+v", chip.String(), label, line.Spans)
	}
}
