package chatprojection

import (
	"fmt"
	"strings"
	"testing"

	"crude/tui/rendering"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/attachment"
	"crude/types/conversation"
)

func TestAttachmentSourceSpansSurviveMarkdownAndWrapping(t *testing.T) {
	const label = "[Pasted Text1]"
	for _, text := range []string{
		"Literal " + label + " then **attached** " + label + " end",
		"Literal " + label + " then `" + label + "` end",
		"Literal " + label + "\n\n```text\n" + label + "\n```",
		"Literal " + label + " then " + "\ue000\ue001 " + label + " 界 tail",
	} {
		for _, width := range []int{8, 16, 40, 80} {
			t.Run(fmt.Sprintf("%d/%s", width, text), func(t *testing.T) {
				start := len([]rune(text[:strings.LastIndex(text, label)]))
				target := attachment.Target{Start: start, End: start + len([]rune(label)), Label: label, ReferenceID: "exact-id"}
				th := theme.DefaultDark()
				msg := conversation.ChatMessage{InternalID: "source", Role: conversation.RoleUser, Content: text, Attachments: []attachment.Target{target}}
				rendered := renderUserMessage(msg, renderContext{contentWidth: width, mdRenderer: rendering.MakeMdRenderer(width, th), tokens: ui.NewTokenSet(th)}, true)
				var actionText strings.Builder
				for _, row := range rendered.native {
					if row.VisibleWidth() > width {
						t.Fatalf("unbounded row width %d > %d: %q", row.VisibleWidth(), width, row.PlainText())
					}
					for _, span := range row.Spans {
						if span.Action != nil {
							payload, ok := span.Action.Payload.(ChatAttachmentOpenPayload)
							if !ok || payload.Target != target {
								t.Fatalf("wrong identity %+v", span.Action)
							}
							actionText.WriteString(span.Text)
						}
					}
				}
				if got := actionText.String(); got != label && strings.ReplaceAll(got, " ", "") != strings.ReplaceAll(label, " ", "") {
					t.Fatalf("lost or falsely linked source span: %q", got)
				}
				plain := strings.Join(rendered.lines, "\n")
				if strings.ContainsRune(plain, '\ue002') {
					t.Fatal("internal marker escaped into rendered/copy text")
				}
			})
		}
	}
}

func TestWaitingPromptWrapsWithoutMovingAttachmentOrCopySource(t *testing.T) {
	const label = "[Pasted Text1]"
	const text = "Check " + label + " then\nverify 界 and سلام"
	target := attachment.Target{Start: 6, End: 6 + len(label), Label: label, ReferenceID: "ref"}
	msg := conversation.ChatMessage{InternalID: "queued", Role: conversation.RoleUser, Content: text, Attachments: []attachment.Target{target}, PendingSteering: true}
	for _, width := range []int{14, 24, 42, 80} {
		rows := renderUserMessage(msg, renderContext{contentWidth: width}, true)
		var linked, copied strings.Builder
		for _, row := range rows.native {
			if row.VisibleWidth() > width || !strings.HasPrefix(row.PlainText(), "│ ") {
				t.Fatalf("width %d: %q", width, rows.lines)
			}
			for _, span := range row.Spans {
				if span.Action != nil {
					if span.Action.Payload.(ChatAttachmentOpenPayload).Target != target {
						t.Fatalf("wrong attachment: %+v", span.Action)
					}
					linked.WriteString(span.Text)
				}
				if span.Copy.Valid() {
					copied.WriteString(span.Copy.Text.Value[span.Copy.Start:span.Copy.End])
				}
			}
		}
		plain := strings.Join(rows.lines, "\n")
		words := func(s string) string { return strings.Join(strings.Fields(s), "") }
		if !strings.HasPrefix(plain, "│ ● Check") || strings.Count(plain, "●") != 1 || !strings.HasSuffix(plain, "· Waiting") ||
			words(linked.String()) != words(label) || words(copied.String()) != words(text) {
			t.Fatalf("width %d: %q, linked %q, copied %q", width, plain, linked.String(), copied.String())
		}
		cancelled := msg
		cancelled.PendingSteering, cancelled.LifecyclePhase = false, conversation.InputCancelled
		static := renderUserMessage(cancelled, renderContext{contentWidth: width}, true)
		linked.Reset()
		copied.Reset()
		for _, line := range static.native {
			if line.VisibleWidth() > width || static.frameSensitive {
				t.Fatalf("cancelled prompt animates or overflows %d: %q", width, static.lines)
			}
			for _, span := range line.Spans {
				if span.Copy.Valid() {
					copied.WriteString(span.Copy.Text.Value[span.Copy.Start:span.Copy.End])
				}
				if span.Action != nil && span.Action.Payload.(ChatAttachmentOpenPayload).Target == target {
					linked.WriteString(span.Text)
				}
			}
		}
		if !strings.HasSuffix(strings.Join(static.lines, "\n"), "· Cancelled") ||
			words(copied.String()) != words(text) || words(linked.String()) != words(label) {
			t.Fatalf("cancelled prompt at %d: %q, linked %q, copied %q", width, static.lines, linked.String(), copied.String())
		}
	}
}

func TestLiteralAttachmentLabelsHaveNoInlineActions(t *testing.T) {
	msg := conversation.ChatMessage{Role: conversation.RoleUser, Content: "[Pasted Text1] [Pasted IMG1] literal prose"}
	for _, row := range renderUserMessage(msg, renderContext{contentWidth: 80}, true).native {
		for _, span := range row.Spans {
			if span.Action != nil {
				t.Fatal("literal label became attachment")
			}
		}
	}
}
