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
	check("speech account", map[string]string{"q1": "Copy ", "a1": "Copy Read ", "q2": "Copy ", "a2": "Copy Read "})
	r.SetMessageActions("agent", true, "a1", false, false)
	check("while the first reply is read", map[string]string{"q1": "Copy ", "a1": "Copy Stop ", "q2": "Copy ", "a2": "Copy Read "})
	r.SetMessageActions("agent", true, "a2", true, false)
	check("while it waits for the next reply", map[string]string{"q1": "Copy ", "a1": "Copy Read ", "q2": "Copy ", "a2": "Copy Wait "})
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
			if got := shown(); brief && !maps.Equal(got, map[string]string{"q1": "Copy ", "a1": "Copy Stop ", "q2": "Copy ", "a2": "Copy Read "}) {
				t.Errorf("compact view at %d: %q", width, got)
			}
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
