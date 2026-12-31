package shellchat

import (
	"math/rand"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode"

	tea "charm.land/bubbletea/v2"

	"crude/tui/chatprojection"
	"crude/tui/rendering"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/conversation"
)

// liveChat is a chat that agents write to while a person selects text in it,
// through the real projection and the real screen.
type liveChat struct {
	t        *testing.T
	theme    *theme.Theme
	renderer *chatprojection.Renderer
	screen   *Screen
	messages []conversation.ChatMessage
	version  uint64
	width    int
	height   int
	flat     []string
}

func newLiveChat(t *testing.T, messages ...conversation.ChatMessage) *liveChat {
	t.Helper()
	th := theme.DefaultDark()
	c := &liveChat{t: t, theme: th, renderer: chatprojection.NewRenderer(th), screen: New(th), messages: messages, width: 72, height: 60}
	c.renderer.SetSize(c.width, c.height)
	c.renderer.SetChatAreaBounds(0, c.height)
	c.show()
	return c
}

// show takes the state of the messages to the screen, as each frame does.
func (c *liveChat) show() {
	c.version++
	for i := range c.messages {
		if c.messages[i].Time.IsZero() {
			c.messages[i].Time = time.Unix(1000+int64(i), 0)
		}
	}
	c.renderer.KeepSelected(c.screen.SelectedRows())
	c.renderer.SyncMessages(slices.Clone(c.messages), c.version, 0)
	c.frame()
}

// frame exports and installs the rows once more.
func (c *liveChat) frame() {
	snapshot := c.renderer.ExportMessageRowsSnapshot(c.width)
	c.screen.SetMessages(snapshot.Rows, PaintParams{
		SourceID: snapshot.SourceID, Generation: snapshot.Generation, BaseGeneration: snapshot.BaseGeneration,
		ChangedIndices: snapshot.ChangedIndices, StructureChanged: snapshot.StructureChanged,
		Compose: ComposeParams{InnerW: c.width, PadLR: 2, Theme: c.theme}, PaneLineMap: snapshot.PaneLineMap,
	})
	c.flat = flattenMessageLines(snapshot.Rows)
	height := min(c.height, len(c.flat)) // a short chat stands at the bottom of a taller view
	c.screen.SyncScrollMetrics(height, snapshot.ContentHeight)
	c.screen.Layout(ui.LayoutContext{}, ui.Rect{W: c.width + 4, H: height})
}

// place is where a text is painted: its content row and column.
func (c *liveChat) place(text string) (line, col int) {
	c.t.Helper()
	for y, painted := range c.flat {
		if before, _, ok := strings.Cut(rendering.StripAnsi(painted), text); ok {
			return y, rendering.VisibleWidth(before)
		}
	}
	c.t.Fatalf("%q is not painted in:\n%s", text, rendering.StripAnsi(strings.Join(c.flat, "\n")))
	return 0, 0
}

// drag selects from the start of one text to the end of another and lets go.
func (c *liveChat) drag(from, to string) string {
	c.t.Helper()
	c.screen.list.Scroll().ScrollTo(0)
	line, col := c.place(from)
	ctx := ui.EventContext{LocalX: 2 + col, LocalY: line - c.screen.list.Scroll().Offset()}
	c.screen.Handle(ctx, ui.MouseClickEvent(tea.MouseClickMsg{Button: tea.MouseLeft}))
	line, col = c.place(to)
	ctx.LocalX, ctx.LocalY = 2+col+rendering.VisibleWidth(to), line-c.screen.list.Scroll().Offset()
	c.screen.Handle(ctx, ui.MouseMotionEvent(tea.MouseMotionMsg{Button: tea.MouseLeft}))
	c.screen.Handle(ctx, ui.MouseReleaseEvent(tea.MouseReleaseMsg{Button: tea.MouseLeft}))
	return c.screen.SelectedText()
}

func (c *liveChat) message(id string) *conversation.ChatMessage {
	for i := range c.messages {
		if c.messages[i].InternalID == id {
			return &c.messages[i]
		}
	}
	c.t.Fatalf("no message %q", id)
	return nil
}

// words is a text without what its layout adds: wraps, rules and borders.
func words(text string) string {
	return strings.Join(strings.FieldsFunc(text, func(r rune) bool { return unicode.IsSpace(r) || r == '·' || r >= '─' && r <= '╿' }), " ")
}

func workingChat() []conversation.ChatMessage {
	return []conversation.ChatMessage{
		{InternalID: "ask", Role: conversation.RoleUser, Content: "Please look at the server logs"},
		{InternalID: "plan", Role: conversation.RoleAssistant, ModelID: "m", Content: "First **bold words** in a paragraph.\n\n```go\nfunc serve() {}\n```\n\n| Name | Port |\n|---|---|\n| proxy | 1080 |\n\nThe last line of the plan."},
		{InternalID: "run", Role: conversation.RoleTool, ToolName: "execute_command", ToolID: "c1", ToolArgs: "make logs", ToolCommand: "make logs", ToolStatus: "error", Content: "cannot open the log file"},
		{InternalID: "answer", Role: conversation.RoleAssistant, ModelID: "m", Content: "The answer starts here.\n\nIt goes on with more"},
	}
}

// Text that a person selected stays selected while agents work. Every row is a
// part of the chat that they can select; every column is what can happen next.
func TestSelectionStaysWhileTheChatChanges(t *testing.T) {
	selections := []struct{ name, from, to string }{
		{"a question", "look at", "server logs"},
		{"a paragraph", "First", "in a paragraph."},
		{"code", "func", "serve() {}"},
		{"a table", "proxy", "1080"},
		{"a command", "make logs", "cannot open"},
		{"a reply and a command", "The last line", "make logs"},
		{"two messages", "The last line", "The answer starts"},
		{"a question to an answer", "server", "The answer starts here."},
		{"the text that grows", "The answer", "goes on with"},
		{"the end of the text that grows", "goes on", "with more"},
	}
	updates := []struct {
		name string
		run  func(*liveChat)
	}{
		{"nothing", func(*liveChat) {}},
		{"a new message", func(c *liveChat) {
			c.messages = append(c.messages, conversation.ChatMessage{InternalID: "next", Role: conversation.RoleUser, Content: "And then?"})
		}},
		{"more text", func(c *liveChat) { c.message("answer").Content += " words than before" }},
		{"text that becomes Markdown", func(c *liveChat) { c.message("answer").Content += " and **bold** words\n\n- one\n- two\n" }},
		{"a running command", func(c *liveChat) {
			c.messages = append(c.messages, conversation.ChatMessage{InternalID: "work", Role: conversation.RoleTool, ToolName: "execute_command", ToolID: "c2", ToolArgs: "go test", ToolCommand: "go test ./...", ToolStatus: "calling"})
		}},
		{"the end of the stream", func(c *liveChat) {
			c.renderer.SetStreaming(true)
			c.message("answer").Content += " text"
			c.show()
			c.renderer.SetStreaming(false)
		}},
		{"older messages", func(c *liveChat) {
			c.messages = append([]conversation.ChatMessage{{InternalID: "old", Role: conversation.RoleAssistant, Content: "An older reply.\n\nWith two paragraphs.", Time: time.Unix(1, 0)}}, c.messages...)
		}},
		{"another width", func(c *liveChat) { c.width = 40; c.renderer.SetSize(c.width, c.height) }},
		{"a spinner", func(c *liveChat) { c.renderer.SetSpinFrame(3) }},
	}
	for _, selection := range selections {
		t.Run(selection.name, func(t *testing.T) {
			for _, update := range updates {
				t.Run(update.name, func(t *testing.T) {
					c := newLiveChat(t, workingChat()...)
					before := c.drag(selection.from, selection.to)
					if before == "" {
						t.Fatal("nothing was selected")
					}
					update.run(c)
					c.show()
					if got := c.screen.SelectedText(); words(got) != words(before) || !c.screen.HasActiveSelection() {
						t.Errorf("selected %q, then %q", before, got)
					}
				})
			}
		})
	}
}

func toolCall(id, name, status, content string) conversation.ChatMessage {
	return conversation.ChatMessage{InternalID: id, Role: conversation.RoleTool, ToolName: name, ToolID: id, ToolArgs: "make " + id, ToolCommand: "make " + id, ToolStatus: status, Content: content, TurnGeneration: 1}
}

// Work folds while it goes on. A row with selected text stays, in the full
// and in the compact view, until the selection ends.
func TestSelectedRowsDoNotFoldAway(t *testing.T) {
	for _, brief := range []bool{false, true} {
		for _, test := range []struct {
			name     string
			from, to string
			run      func(*liveChat)
		}{
			{"a call that joins a group", "make one", "one", func(c *liveChat) {
				c.messages = append(c.messages, toolCall("two", "execute_command", "success", "fine"), toolCall("three", "execute_command", "success", "fine"))
			}},
			{"many later calls", "make one", "one", func(c *liveChat) {
				for i := range 12 {
					call := toolCall("later"+string(rune('a'+i)), "execute_command", "success", "fine")
					c.messages = append(c.messages, call)
					c.show()
				}
			}},
			{"text before a finished turn", "I will open", "the file", func(c *liveChat) {
				c.messages = append(c.messages, toolCall("two", "execute_command", "success", "fine"),
					conversation.ChatMessage{InternalID: "end", Role: conversation.RoleAssistant, ModelID: "m", Content: "All is done.", TurnGeneration: 1})
				c.show()
				c.renderer.SetWorking(false)
			}},
		} {
			name := "full view/"
			if brief {
				name = "compact view/"
			}
			t.Run(name+test.name, func(t *testing.T) {
				c := newLiveChat(t)
				c.renderer.SetBrief(brief)
				c.renderer.SetWorking(true)
				c.messages = []conversation.ChatMessage{
					{InternalID: "ask", Role: conversation.RoleUser, Content: "Please look at the logs", TurnGeneration: 1},
					{InternalID: "say", Role: conversation.RoleAssistant, ModelID: "m", Content: "I will open the file", TurnGeneration: 1},
					toolCall("one", "execute_command", "success", "fine"),
				}
				c.show()
				before := c.drag(test.from, test.to)
				if words(before) == "" {
					t.Fatal("nothing was selected")
				}
				c.frame()
				test.run(c)
				c.show()
				if got := c.screen.SelectedText(); words(got) != words(before) {
					t.Fatalf("selected %q, then %q in:\n%s", before, got, rendering.StripAnsi(strings.Join(c.flat, "\n")))
				}
			})
		}
	}
}

// When the chat drops a selected message, what is left of the selection stays.
func TestSelectionShrinksWhenAMessageGoesAway(t *testing.T) {
	c := newLiveChat(t, workingChat()...)
	c.drag("server logs", "The answer starts")
	c.messages = c.messages[1:]
	c.show()
	if got := c.screen.SelectedText(); !strings.Contains(got, "First bold words") || !strings.HasSuffix(got, "The answer starts") {
		t.Fatalf("the rest of the selection is %q", got)
	}
	c.messages = c.messages[:1]
	c.show()
	if got := c.screen.SelectedText(); !strings.HasSuffix(got, "The last line of the plan.") {
		t.Fatalf("the rest of the selection is %q", got)
	}
	c.messages = []conversation.ChatMessage{{InternalID: "new", Role: conversation.RoleUser, Content: "Another chat"}}
	c.show()
	if c.screen.HasActiveSelection() {
		t.Fatalf("a selection without its text is %q", c.screen.SelectedText())
	}
}

// Everything can happen in any order. A selection in messages that only grow
// keeps its words, whatever happens around and in them.
func TestSelectionSurvivesRandomWork(t *testing.T) {
	pieces := []string{" more", " **bold** text", "\n\nA new paragraph", "\n\n- one\n- two", "\n\n```go\nx := 1\n```\n\n", " `code`", "\n\n| a | b |\n|---|---|\n| 1 | 2 |\n\n", " [link](https://example.com)", " سلام دنیا", " 漢字 😀"}
	places := [][2]string{{"look at", "server logs"}, {"First", "in a paragraph."}, {"proxy", "1080"}, {"func", "{}"}, {"The last line", "The answer starts"}, {"The answer", "goes on with"}, {"make logs", "log file"}}
	for seed := range int64(400) {
		random := rand.New(rand.NewSource(seed))
		c := newLiveChat(t, workingChat()...)
		place := places[random.Intn(len(places))]
		before := words(c.drag(place[0], place[1]))
		var log []string
		for step := range 25 {
			switch what := random.Intn(8); what {
			case 0, 1, 2:
				last := &c.messages[len(c.messages)-1]
				if last.Role != conversation.RoleAssistant {
					c.messages = append(c.messages, conversation.ChatMessage{InternalID: "reply" + strconv.Itoa(step), Role: conversation.RoleAssistant, ModelID: "m", Content: "So"})
					last = &c.messages[len(c.messages)-1]
				}
				last.Content += pieces[random.Intn(len(pieces))]
				log = append(log, "text")
			case 3:
				c.messages = append(c.messages, toolCall("call"+strconv.Itoa(step), "execute_command", "calling", ""))
				log = append(log, "call")
			case 4:
				for i := range c.messages {
					if c.messages[i].ToolStatus == "calling" {
						c.messages[i].ToolStatus, c.messages[i].Content = "success", "one\ntwo\n"
					}
				}
				log = append(log, "settle")
			case 5:
				c.width = 30 + random.Intn(80)
				if strings.Contains(before, "make logs") {
					c.width += 40 // a narrow chat shortens the line of a command
				}
				c.renderer.SetSize(c.width, c.height)
				log = append(log, "width "+strconv.Itoa(c.width))
			case 6:
				c.messages = append([]conversation.ChatMessage{{InternalID: "old" + strconv.Itoa(step), Role: conversation.RoleUser, Content: "Older text about server logs", Time: time.Unix(1, 0)}}, c.messages...)
				log = append(log, "older")
			case 7:
				c.renderer.SetStreaming(random.Intn(2) == 0)
				c.renderer.SetSpinFrame(step)
				log = append(log, "stream")
			}
			c.show()
			if got := words(c.screen.SelectedText()); got != before {
				t.Fatalf("seed %d, %v: selected %q, then %q", seed, log, before, got)
			}
		}
	}
}
