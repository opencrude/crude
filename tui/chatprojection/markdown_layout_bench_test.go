package chatprojection

import (
	"fmt"
	"strings"
	"testing"

	"crude/tui/rendering"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/conversation"
)

func checklistReply(count int) conversation.ChatMessage {
	var body strings.Builder
	for i := range count {
		fmt.Fprintf(&body, "- Row%04d: **note** with `%04d` and parser 検索\n", i, i)
	}
	body.WriteString("\nLastQuartz899")
	return conversation.ChatMessage{InternalID: "checklist", Role: conversation.RoleAssistant, Content: body.String()}
}

func BenchmarkReplyResize(b *testing.B) {
	for _, count := range []int{4, 1600} {
		b.Run(fmt.Sprint(count), func(b *testing.B) {
			r := NewRenderer(theme.DefaultDark())
			r.SetSize(120, 40)
			r.SetChatAreaBounds(0, 40)
			r.SyncMessages([]conversation.ChatMessage{checklistReply(count)}, 1, 1)
			r.ExportMessageRowsSnapshot(120)
			widths := [...]int{81, 53, 32, 149, 120}
			i := 0
			b.ReportAllocs()
			for b.Loop() {
				width := widths[i%len(widths)]
				i++
				r.SetSize(width, 40)
				s := r.ExportMessageRowsSnapshot(width)
				lines := s.Rows[0].Lines
				if len(lines) < count || !strings.Contains(lines[len(lines)-1], "LastQuartz899") {
					b.Fatalf("incomplete reply at width %d", width)
				}
			}
		})
	}
}

const mixedBenchmarkBody = "## نتیجه\n\n> نسخه Go 1.24 را بررسی کنید.\n\n" +
	"12. پیکربندی `./run.sh --check` را بررسی کنید.\n13. Test the result.\n\n" +
	"| داده | API |\n| --- | --- |\n| آزمایش | v1.2 |\n\n"

func BenchmarkMixedMarkdownLayout(b *testing.B) {
	th := theme.DefaultDark()
	md, tokens := rendering.MakeMdRenderer(80, th), ui.NewTokenSet(th)
	source := strings.Repeat(mixedBenchmarkBody, 4)
	b.Run("Reflow", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			rows, _ := renderMarkdownRows(source, md, tokens)
			for _, row := range rows {
				ArrangedLine(row, 96)
			}
		}
	})
	b.Run("Retained", func(b *testing.B) {
		rows, _ := renderMarkdownRows(source, md, tokens)
		for _, row := range rows {
			ArrangedLine(row, 96)
		}
		b.ReportAllocs()
		for b.Loop() {
			for _, row := range rows {
				ArrangedLine(row, 96)
			}
		}
	})
}

func BenchmarkMixedMarkdownStreamingBlink(b *testing.B) {
	r := NewRenderer(theme.DefaultDark())
	r.SetSize(84, 40) // 80 document columns, just like Reflow.
	r.SetChatAreaBounds(0, 40)
	r.AppendMessage(conversation.ChatMessage{InternalID: "m", Role: conversation.RoleAssistant, Content: mixedBenchmarkBody + strings.Repeat("نتیجه API 1.24 ", 18)})
	r.SetStreaming(true)
	msg := r.sync.Messages[0]
	r.renderSingleMessage(msg)
	b.ReportAllocs()
	for b.Loop() {
		r.spinFrame++
		_, rows := r.renderSingleMessage(msg)
		for _, row := range rows {
			ArrangedLine(row, 96)
		}
	}
}

func BenchmarkReplyDocumentLayout(b *testing.B) {
	th := theme.DefaultDark()
	ctx := renderContext{th: th, tokens: ui.NewTokenSet(th), contentWidth: 80}
	source := strings.Repeat(mixedBenchmarkBody, 4)
	for b.Loop() {
		rows, _ := ctx.replyRows(source, "reply")
		for _, row := range rows {
			ArrangedLine(row, 80)
		}
	}
}
