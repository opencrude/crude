package chatprojection

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"crude/tui/ui"
	"crude/types/attachment"
	"crude/types/conversation"
)

const answeredQuestion = "Q1: What should the demo open with?\nA1: these borders are bad [Pasted IMG1], and the window was stale\n\n" +
	"Q2: Which features would you like to see?\nA2: (no answer)\n\n" +
	"Q3: What should viewers remember?\nA3: [Pasted IMG2] the inline deck is fine"

func answeredQuestionMessage() conversation.ChatMessage {
	msg := conversation.ChatMessage{InternalID: "asked", Role: conversation.RoleTool, ToolName: "question",
		ToolStatus: conversation.ToolStatusSuccess, ToolPreviewPhase: conversation.ToolPreviewDone,
		Content: answeredQuestion, ToolDuration: 234 * time.Second}
	msg.Attachments = attachment.Locate(answeredQuestion, []attachment.Target{
		{ReferenceID: "ref-1", Label: "[Pasted IMG1]"}, {ReferenceID: "ref-2", Label: "[Pasted IMG2]"},
	})
	return msg
}

func readCall(id string) conversation.ChatMessage {
	return conversation.ChatMessage{InternalID: id, Role: conversation.RoleTool, ToolName: "read_file",
		ToolStatus: conversation.ToolStatusSuccess, ToolPreviewPhase: conversation.ToolPreviewDone,
		ToolArgs: id + ".go", Content: "package " + id}
}

// An answered question is its own transcript row between ordinary reads, open
// by default, and reads as questions and answers. Attachments in an answer
// are chips that open the exact retained reference, as in a prompt.
func TestAnsweredQuestionIsOpenSeparateAndHasOpenableChips(t *testing.T) {
	r := newActivityRenderer()
	r.SyncMessages([]conversation.ChatMessage{readCall("one"), readCall("two"), answeredQuestionMessage(), readCall("three"), readCall("four")}, 1, 0)
	rows, _, _ := r.ExportMessageRows(100)
	var question *MessageRow
	for i := range rows {
		if rows[i].ID == "asked" {
			question = &rows[i]
		} else if strings.Contains(strings.Join(rows[i].Lines, "\n"), "What should the demo open with?") {
			t.Fatalf("row %q groups the question with other calls:\n%s", rows[i].ID, strings.Join(rows[i].Lines, "\n"))
		}
	}
	if question == nil {
		t.Fatal("the answered question has no row of its own")
	}
	text := strings.Join(question.Lines, "\n")
	for _, want := range []string{"Asked", "3m 54s", "What should the demo open with?", "these borders are bad [Pasted IMG1], and the window was stale", "No answer", "[Pasted IMG2] the inline deck is fine"} {
		if !strings.Contains(text, want) {
			t.Fatalf("open question row is missing %q:\n%s", want, text)
		}
	}
	for _, raw := range []string{"Q1:", "A1:", "(no answer)", "seconds"} {
		if strings.Contains(text, raw) {
			t.Fatalf("question row shows the raw %q:\n%s", raw, text)
		}
	}
	opened := map[string]string{}
	for _, line := range question.Native {
		for _, span := range line.Spans {
			if span.Action == nil || span.Action.ID != ChatAttachmentOpenActionID {
				continue
			}
			payload := span.Action.Payload.(ChatAttachmentOpenPayload)
			if payload.MessageID != "asked" || !payload.Target.Valid(answeredQuestion) {
				t.Fatalf("chip opens a wrong target: %+v", payload)
			}
			opened[payload.Target.ReferenceID] += span.Text
			if span.BgRole != ui.ColorSelection {
				t.Fatalf("chip %q is not painted as a chip", span.Text)
			}
		}
	}
	if opened["ref-1"] != "[Pasted IMG1]" || opened["ref-2"] != "[Pasted IMG2]" {
		t.Fatalf("answer chips = %v, want both attachments", opened)
	}

	// Everything fits: the row offers nothing to open.
	if strings.ContainsAny(question.Lines[1], ui.DisclosureGlyph(r.Tokens(), false)+ui.DisclosureGlyph(r.Tokens(), true)) || strings.Contains(text, "Expand for full text") {
		t.Fatalf("a short question row offers to open:\n%s", text)
	}
}

// A long question and a long answer show their first rows, ended by an
// ellipsis, until the person opens the row; opening shows all of the text,
// and closing bounds it again.
func TestLongQuestionAndAnswerShowTheirStartUntilOpened(t *testing.T) {
	question := strings.Repeat("Which parts of the pane layout should stay fixed when the window narrows? ", 6)
	var answer strings.Builder
	for i := range 12 {
		fmt.Fprintf(&answer, "Paragraph %02d of a long answer that explains a decision in detail.\n", i)
	}
	content := "Q1: " + strings.TrimSpace(question) + "\nA1: " + strings.TrimSpace(answer.String())
	msg := conversation.ChatMessage{InternalID: "asked", Role: conversation.RoleTool, ToolName: "question",
		ToolStatus: conversation.ToolStatusSuccess, ToolPreviewPhase: conversation.ToolPreviewDone, Content: content}
	r := newActivityRenderer()
	r.SyncMessages([]conversation.ChatMessage{msg}, 1, 0)
	row := func() MessageRow {
		rows, _, _ := r.ExportMessageRows(100)
		for _, row := range rows {
			if row.ID == "asked" {
				return row
			}
		}
		t.Fatal("the answered question has no row")
		return MessageRow{}
	}
	closed := row()
	text := strings.Join(closed.Lines, "\n")
	if !strings.Contains(closed.Lines[1], ui.DisclosureGlyph(r.Tokens(), false)) || !strings.Contains(text, "Expand for full text") {
		t.Fatalf("a long question row does not offer to open:\n%s", text)
	}
	if !strings.Contains(text, "Paragraph 00") || strings.Contains(text, "Paragraph 11") {
		t.Fatalf("the closed row does not show only the start of the answer:\n%s", text)
	}
	questionRows, answerRows := 0, 0
	for _, line := range closed.Lines {
		switch {
		case strings.Contains(line, "pane layout") || strings.Contains(line, "narrows"):
			questionRows++
		case strings.Contains(line, "Paragraph"):
			answerRows++
		}
	}
	if questionRows > questionPreviewRows || answerRows > answerPreviewRows || strings.Count(text, "…") != 2 {
		t.Fatalf("closed row shows %d question and %d answer rows:\n%s", questionRows, answerRows, text)
	}
	r.ToggleDisclosure("asked")
	open := row()
	text = strings.Join(open.Lines, "\n")
	if !strings.Contains(open.Lines[1], ui.DisclosureGlyph(r.Tokens(), true)) || strings.Contains(text, "Expand for full text") || strings.Contains(text, "…") {
		t.Fatalf("the open row still bounds its text:\n%s", text)
	}
	if !strings.Contains(text, "Paragraph 11 of a long answer") || strings.Count(text, "pane layout") != 6 {
		t.Fatalf("the open row does not show all of the text:\n%s", text)
	}
	r.ToggleDisclosure("asked")
	if again := strings.Join(row().Lines, "\n"); strings.Contains(again, "Paragraph 11") {
		t.Fatal("closing the row does not bound the text again")
	}
}

// An answered question reads in the transcript's own vocabulary, not a style
// of its own: the tool rail continues on every row, the question is quiet ink,
// the answer branches from it with the activity tree's connector in full ink,
// and a wrapped answer stays aligned under its text without splitting a chip.
// Only the chips carry a background, as in a prompt; no row paints an accent,
// warning or error color.
func TestAnsweredQuestionReadsInTheTranscriptVocabulary(t *testing.T) {
	msg := answeredQuestionMessage()
	var ml messageLines
	if !ml.appendQuestionAnswers(msg, 24, false) {
		t.Fatal("the answer list was not recognized")
	}
	gutter := structuredGutter(24)
	branches, hangs := 0, 0
	for i, line := range ml.lines {
		if !strings.HasPrefix(line, gutter) && line != strings.TrimRight(gutter, " ") {
			t.Fatalf("row %d leaves the tool rail: %q", i, line)
		}
		text := strings.TrimPrefix(line, gutter)
		switch {
		case strings.HasPrefix(text, "└─ "):
			branches++
		case strings.HasPrefix(text, "   ") && strings.TrimSpace(text) != "":
			hangs++
		}
		if strings.Contains(line, "[Pasted") && !strings.Contains(line, "[Pasted IMG") {
			t.Fatalf("row %d splits a chip: %q", i, line)
		}
		for _, span := range ml.native[i].Spans {
			chip := span.Action != nil && span.Action.ID == ChatAttachmentOpenActionID
			if span.BgSet && !chip || span.BGSet {
				t.Fatalf("row %d paints a background behind %q", i, span.Text)
			}
			switch span.Role {
			case ui.ColorAccent, ui.ColorWarning, ui.ColorError:
				if !chip {
					t.Fatalf("row %d paints %q in a color of its own", i, span.Text)
				}
			}
			if strings.Contains(span.Text, "What should the demo") && span.Role != ui.ColorMuted {
				t.Fatalf("the question is not in quiet ink: %+v", span)
			}
			if strings.Contains(span.Text, "these borders") && span.Role != ui.ColorFg {
				t.Fatalf("the answer is not in full ink: %+v", span)
			}
		}
	}
	if branches != 3 || hangs < 3 {
		t.Fatalf("want one branch per answer and aligned wrapped rows, got %d branches and %d wrapped rows:\n%s",
			branches, hangs, strings.Join(ml.lines, "\n"))
	}
}

// A result that is not an answer list keeps the ordinary rows.
func TestQuestionResultThatIsNotAnswersKeepsPlainRows(t *testing.T) {
	for _, content := range []string{
		"Answer supplied by agent \"x\", not by the human user:\nQ1: a\nA1: b",
		"Q1: missing answer",
		"Q2: out of order\nA2: x",
	} {
		if _, ok := parseQuestionAnswers(content); ok {
			t.Fatalf("%q was read as an answer list", content)
		}
	}
}
