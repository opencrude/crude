package shellchat_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"crude/tui/chatprojection"
	"crude/tui/screens/shellchat"
	"crude/tui/theme"
	"crude/types/conversation"
)

// A chat screen that did not install every export of its renderer (a hidden
// tab, or a frame that exported twice and installed only the second snapshot)
// must not apply the newest snapshot's changed indices as if they were the
// whole difference. Doing so kept the old height of a reply that grew while
// unseen: the reply was cut after its old last row and the rest of the
// viewport stayed blank until an unrelated structure change rebuilt the list.
func TestScreenRebuildsWhenItMissedAnExport(t *testing.T) {
	th := theme.DefaultDark()
	const width, height = 60, 40
	renderer := chatprojection.NewRenderer(th)
	renderer.SetSize(width, height)
	renderer.SetChatAreaBounds(0, height)
	user := conversation.ChatMessage{InternalID: "user", Role: conversation.RoleUser, Content: "first", Time: time.Unix(1000, 0)}
	reply := conversation.ChatMessage{InternalID: "reply", Role: conversation.RoleAssistant, Content: "Short start.", ModelID: "m", Time: time.Unix(1001, 0)}
	renderer.SyncMessages([]conversation.ChatMessage{user, reply}, 1, 0)

	screen := shellchat.New(th)
	install := func(snapshot chatprojection.MessageRowsSnapshot) {
		screen.SetMessages(snapshot.Rows, shellchat.PaintParams{
			SourceID: snapshot.SourceID, Generation: snapshot.Generation, BaseGeneration: snapshot.BaseGeneration,
			ChangedIndices: snapshot.ChangedIndices, StructureChanged: snapshot.StructureChanged,
			Compose: shellchat.ComposeParams{InnerW: width - 4, PadLR: 2, Theme: th}, PaneLineMap: snapshot.PaneLineMap,
		})
		screen.SyncScrollMetrics(height, snapshot.ContentHeight)
	}
	install(renderer.ExportMessageRowsSnapshot(width))

	// The reply keeps streaming while this screen is not installed.
	var grown strings.Builder
	grown.WriteString("Short start.\n\n")
	for i := 1; i <= 8; i++ {
		fmt.Fprintf(&grown, "- **Point %d:** later text the user never saw.\n", i)
	}
	reply.Content = grown.String()
	renderer.SyncChanges([]conversation.ChatMessage{reply}, nil, []string{"user", "reply"}, 2, 0)
	missed := renderer.ExportMessageRowsSnapshot(width)
	if !missed.StructureChanged {
		t.Fatal("the grown reply must change the transcript structure")
	}
	// A later same-height change produces a delta against the missed export.
	user.Content = "fixed"
	renderer.SyncChanges([]conversation.ChatMessage{user}, nil, []string{"user", "reply"}, 3, 0)
	latest := renderer.ExportMessageRowsSnapshot(width)
	if latest.StructureChanged {
		t.Fatal("test setup: the latest export should be a same-height delta")
	}
	if latest.BaseGeneration != missed.Generation {
		t.Fatalf("delta base=%d, want the previous export %d", latest.BaseGeneration, missed.Generation)
	}
	install(latest)

	buf := screen.PaintTestBuffer(width, latest.ContentHeight)
	var painted strings.Builder
	for y := 0; y < latest.ContentHeight; y++ {
		painted.WriteString(shellchat.PlainRow(buf, y, width))
		painted.WriteByte('\n')
	}
	for i := 1; i <= 8; i++ {
		if want := fmt.Sprintf("Point %d:", i); !strings.Contains(painted.String(), want) {
			t.Fatalf("reply row %q is not painted after a missed export:\n%s", want, painted.String())
		}
	}
}

// Offscreen work may have no budget left. Every row that lands in the
// viewport must still be ready in this publication, not on the next tick.
func FuzzChatViewport(f *testing.F) {
	f.Add([]byte{99, 5, 48})    // scroll back, replace the tail, settle the turn
	f.Add([]byte{50, 152, 152}) // scroll back, then replace messages without changing their number
	f.Add([]byte{0, 1, 2, 3, 4, 5, 6})
	f.Add([]byte{97, 30, 240, 2, 193, 5, 129, 22})
	f.Fuzz(func(t *testing.T, actions []byte) {
		th := theme.DefaultDark()
		view, renderer := shellchat.New(th), chatprojection.NewRenderer(th)
		clock := time.Unix(1000, 0)
		renderer.MaterializeClock = func() time.Time {
			clock = clock.Add(time.Second)
			return clock
		}
		scroll := view.ScrollModel()
		renderer.BindScroll(scroll)
		renderer.SetContentPad(2)
		width, height := 72, 16
		var messages []conversation.ChatMessage
		for i := range 48 {
			role := []string{conversation.RoleUser, conversation.RoleTool, conversation.RoleAssistant}[i%3]
			m := conversation.ChatMessage{InternalID: fmt.Sprint(i), Role: role, Time: clock, TurnGeneration: uint64(i/3 + 1),
				Content: strings.Repeat("Visible text wraps across rows. ", 1+i%12)}
			if role == conversation.RoleTool {
				m.ToolName, m.ToolStatus, m.ToolArgs = "read_file", conversation.ToolStatusSuccess, "notes.txt"
			}
			messages = append(messages, m)
		}
		renderer.SyncMessages(messages, 1, 1)
		for step := 0; step <= min(len(actions), 32); step++ {
			if step > 0 {
				action := int(actions[step-1])
				switch action % 7 {
				case 0:
					scroll.StickToBottom()
				case 1:
					scroll.SetAutoScroll(false)
					scroll.ScrollTo(action * scroll.MaxOffset() / 255)
				case 2:
					renderer.SetBrief(!renderer.Brief())
				case 3:
					width = 26 + action/2
				case 4:
					height = 7 + action/8
				case 5:
					n := 8 + action%40
					next := slices.Clone(messages[:n])
					if action >= 128 {
						// One message leaves and another arrives: the rows
						// after it move, but their number can stay the same.
						next = slices.Delete(next, n/2, n/2+1)
						next = append(next, conversation.ChatMessage{InternalID: fmt.Sprint("new", step), Role: conversation.RoleUser,
							Time: clock, TurnGeneration: 99, Content: "A new question."})
					}
					renderer.SyncMessages(next, uint64(step+1), 1)
				case 6:
					renderer.SetWorking(action%2 == 0)
				}
			}
			renderer.SetChatAreaBounds(0, height)
			renderer.SetSize(width, height)
			snapshot := renderer.ExportMessageRowsSnapshot(width - 4)
			view.SyncScrollMetrics(height, snapshot.ContentHeight)
			view.SetMessages(snapshot.Rows, shellchat.PaintParams{
				SourceID: snapshot.SourceID, Generation: snapshot.Generation, BaseGeneration: snapshot.BaseGeneration,
				ChangedIndices: snapshot.ChangedIndices, StructureChanged: snapshot.StructureChanged,
				Compose: shellchat.ComposeParams{Theme: th, InnerW: width - 4, PadLR: 2},
			})
			buf := view.PaintTestBuffer(width, height)
			top, total := scroll.Offset(), 0
			held := renderer.Rows()
			if len(held) != len(snapshot.Rows) {
				t.Fatalf("step %d: exported %d rows, renderer holds %d", step, len(snapshot.Rows), len(held))
			}
			for i, row := range snapshot.Rows {
				if row.ID != held[i].ID || len(row.Lines) != len(held[i].Lines) {
					t.Fatalf("step %d: row %d exported %q with %d lines, renderer holds %q with %d", step, i, row.ID, len(row.Lines), held[i].ID, len(held[i].Lines))
				}
				end := total + max(1, len(row.Lines))
				if total < top+height && end > top && row.Version == 0 {
					t.Fatalf("step %d: unrendered %q at rows %d:%d, viewport %d:%d", step, row.ID, total, end, top, top+height)
				}
				total = end
			}
			if total != snapshot.ContentHeight || scroll.Content() != total {
				t.Fatalf("step %d: exported %d, renderer %d, scroll %d", step, total, snapshot.ContentHeight, scroll.Content())
			}
			visible := false
			for y := range height {
				if strings.Trim(shellchat.PlainRow(buf, y, width), " │┃█▐▕") != "" {
					visible = true
					break
				}
			}
			if !visible {
				t.Fatalf("step %d: no painted text in the viewport", step)
			}
		}
	})
}
