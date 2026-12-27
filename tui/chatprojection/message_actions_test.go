package chatprojection

import (
	"maps"
	"strings"
	"testing"
	"time"

	"crude/tui/rendering"
	"crude/tui/theme"
	"crude/types/conversation"
)

// Each message has Copy beside its time, and each reply has Read aloud. The
// reply that is read has Stop there.
func TestMessagesOfferCopyAndReadAloudBesideTheTime(t *testing.T) {
	r := NewRenderer(theme.DefaultDark())
	r.SetSize(90, 40)
	r.SetChatAreaBounds(0, 40)
	at := time.Now()
	for _, message := range []conversation.ChatMessage{
		{InternalID: "q1", Role: conversation.RoleUser, Content: "First?", Time: at},
		{InternalID: "a1", Role: conversation.RoleAssistant, ModelID: "model", Content: "One.", Time: at},
		{InternalID: "q2", Role: conversation.RoleUser, Content: "Second?", Time: at},
		{InternalID: "a2", Role: conversation.RoleAssistant, ModelID: "model", Content: "Two.", Time: at},
	} {
		r.AppendMessage(message)
	}
	shown := func() map[string]string {
		rows, _, _ := r.ExportMessageRows(r.width)
		out := map[string]string{}
		for _, row := range rows {
			for _, line := range row.Native {
				if width := line.VisibleWidth(); width > r.width {
					t.Errorf("a header of %d cells at width %d: %q", width, r.width, line.PlainText())
				}
				for _, span := range line.Spans {
					if span.Action != nil {
						_, id, _ := strings.Cut(span.Action.Payload.(string), "\x00")
						out[id] = strings.Join(strings.Fields(out[id]+" "+span.Text), " ") + " "
					}
				}
			}
		}
		return out
	}
	check := func(name string, want map[string]string) {
		t.Helper()
		if got := shown(); !maps.Equal(got, want) {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}
	check("no owner", map[string]string{})
	r.SetMessageActions("agent", false, "", false, false)
	check("no speech account", map[string]string{"q1": "Copy ", "a1": "Copy ", "q2": "Copy ", "a2": "Copy "})
	r.SetMessageActions("agent", true, "", false, false)
	check("speech account", map[string]string{"q1": "Copy ", "a1": "Read Copy ", "q2": "Copy ", "a2": "Read Copy "})
	r.SetMessageActions("agent", true, "a1", false, false)
	check("while the first reply is read", map[string]string{"q1": "Copy ", "a1": "Stop Copy ", "q2": "Copy ", "a2": "Read Copy "})
	r.SetMessageActions("agent", true, "a2", true, false)
	check("while it waits for the next reply", map[string]string{"q1": "Copy ", "a1": "Read Copy ", "q2": "Copy ", "a2": "Wait Copy "})
	r.SetMessageActions("agent", true, "a1", false, false)
	if id, text := r.ReplyAfter("a1"); id != "a2" || text != "Two." {
		t.Errorf("the reply after the first is %q %q", id, text)
	}
	for _, brief := range []bool{false, true} {
		r.SetBrief(brief)
		for _, width := range []int{90, 60, 40, 28, 20} {
			r.SetSize(width, 40)
			// Narrow headers give the room to the name; the compact view always
			// has the actions, after the words.
			if got := shown(); brief && !maps.Equal(got, map[string]string{"q1": "Copy ", "a1": "Stop Copy ", "q2": "Copy ", "a2": "Read Copy "}) {
				t.Errorf("compact view at %d: %q", width, got)
			}
		}
	}
}

// A message without Read aloud has no empty place for it, and the time and Copy
// still make one column.
func TestMessageWithoutReadAloudHasNoGap(t *testing.T) {
	for _, touch := range []bool{false, true} {
		r := NewRenderer(theme.DefaultDark())
		r.SetSize(90, 40)
		r.SetChatAreaBounds(0, 40)
		at := time.Now()
		r.AppendMessage(conversation.ChatMessage{InternalID: "q", Role: conversation.RoleUser, Content: "First?", Time: at})
		r.AppendMessage(conversation.ChatMessage{InternalID: "a", Role: conversation.RoleAssistant, ModelID: "model", Content: "One.", Time: at})
		r.SetMessageActions("agent", true, "", false, touch)
		rows, _, _ := r.ExportMessageRows(r.width)
		var headers []string
		for _, row := range rows {
			for _, line := range row.Native {
				if text := line.PlainText(); strings.Contains(text, "Copy") {
					headers = append(headers, text)
					last := line.Spans[len(line.Spans)-1]
					if last.Action == nil || last.Action.ID != CopyMessageActionID {
						t.Errorf("touch %v: the row ends with %q: %q", touch, last.Text, text)
					}
				}
			}
		}
		if len(headers) != 2 {
			t.Fatalf("touch %v: headers %q", touch, headers)
		}
		clock := rendering.FormatTimeLabel(at)
		for _, mark := range []string{clock, "Copy"} {
			question, reply := strings.Split(headers[0], mark)[0], strings.Split(headers[1], mark)[0]
			if rendering.VisibleWidth(question) != rendering.VisibleWidth(reply) {
				t.Errorf("touch %v: %q is not in one column:\n%s\n%s", touch, mark, headers[0], headers[1])
			}
		}
		if before, _, _ := strings.Cut(headers[0], clock); !strings.HasSuffix(before, "─ ") {
			t.Errorf("touch %v: a gap before the time: %q", touch, headers[0])
		}
		if !strings.Contains(headers[1], "─ Read  "+clock) && !touch {
			t.Errorf("Read has no even space before the time: %q", headers[1])
		}
	}
}

// A finger gets wide actions at the end of the row, at the same place in every
// message, whatever the length of its words.
func TestFingerActionsHaveOnePlace(t *testing.T) {
	r := NewRenderer(theme.DefaultDark())
	r.SetBrief(true)
	at := time.Now()
	for _, message := range []conversation.ChatMessage{
		{InternalID: "q1", Role: conversation.RoleUser, Content: "Name two stars.", Time: at},
		{InternalID: "a1", Role: conversation.RoleAssistant, ModelID: "model", Content: "Sirius, Vega", Time: at},
		{InternalID: "q2", Role: conversation.RoleUser, Content: "Reply only with the names of two oceans", Time: at},
		{InternalID: "a2", Role: conversation.RoleAssistant, ModelID: "model", Content: "Pacific Ocean and Atlantic Ocean", Time: at},
	} {
		r.AppendMessage(message)
	}
	r.SetMessageActions("agent", true, "", false, true)
	for _, width := range []int{60, 43, 32} {
		r.SetSize(width, 40)
		r.SetChatAreaBounds(0, 40)
		rows, _, _ := r.ExportMessageRows(r.width)
		places := map[string]map[int]bool{}
		for _, row := range rows {
			for _, line := range row.Native {
				x := 0
				for _, span := range line.Spans {
					w := rendering.VisibleWidth(span.Text)
					if span.Action != nil {
						if w < fingerCells {
							t.Errorf("width %d: %q is %d cells wide", width, span.Text, w)
						}
						if places[span.Action.ID] == nil {
							places[span.Action.ID] = map[int]bool{}
						}
						places[span.Action.ID][x] = true
					}
					x += w
				}
			}
		}
		for id, columns := range places {
			if len(columns) != 1 {
				t.Errorf("width %d: %s stands in columns %v", width, id, columns)
			}
		}
		if len(places) != 2 {
			t.Errorf("width %d: actions %v", width, places)
		}
	}
}
