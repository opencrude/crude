package chatprojection

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"crude/agent/provider"
	"crude/tui/ui"
	"crude/types/conversation"
	"crude/types/toolresult"
)

// briefChat is a conversation in the compact view.
type briefChat struct {
	t        testing.TB
	r        *Renderer
	scroll   *ui.ScrollModel
	messages []conversation.ChatMessage
	version  uint64
	clock    time.Time
}

func newBriefChat(t testing.TB) *briefChat {
	c := &briefChat{t: t, r: newActivityRenderer(), scroll: ui.NewScrollModel(), clock: time.Date(2026, 3, 4, 10, 0, 0, 0, time.Local)}
	c.scroll.SetAutoScroll(true)
	c.r.BindScroll(c.scroll)
	c.r.MaterializeBudget = time.Hour // one frame settles everything
	c.r.SetBrief(true)
	return c
}

func (c *briefChat) add(messages ...conversation.ChatMessage) {
	for _, msg := range messages {
		c.clock = c.clock.Add(10 * time.Second)
		msg.Time = c.clock
		c.messages = append(c.messages, msg)
	}
	c.version++
	c.r.SyncMessages(c.messages, c.version, 0)
}

func (c *briefChat) text() string {
	rows, _, height := c.r.ExportMessageRows(100)
	c.scroll.SetViewport(20)
	c.scroll.SetContent(height)
	if c.scroll.AutoScroll() {
		c.scroll.ApplyAutoScroll()
	}
	var lines []string
	for _, row := range rows {
		lines = append(lines, row.Lines...)
	}
	return strings.Join(lines, "\n")
}

func (c *briefChat) rowIDs() []string {
	rows, _, _ := c.r.ExportMessageRows(100)
	ids := make([]string, len(rows))
	for i, row := range rows {
		ids[i] = row.ID
	}
	return ids
}

// shows checks the rows on screen: every wanted text, and none of the others.
func (c *briefChat) shows(want, hidden []string) {
	c.t.Helper()
	text := c.text()
	for _, part := range want {
		if !strings.Contains(text, part) {
			c.t.Errorf("missing %q in:\n%s", part, text)
		}
	}
	for _, part := range hidden {
		if strings.Contains(text, part) {
			c.t.Errorf("%q shows in:\n%s", part, text)
		}
	}
}

func user(id, text string) conversation.ChatMessage {
	return conversation.ChatMessage{InternalID: id, Role: conversation.RoleUser, Content: text}
}

func reply(id, text string) conversation.ChatMessage {
	return conversation.ChatMessage{InternalID: id, Role: conversation.RoleAssistant, ModelID: "model-a", Content: text}
}

func call(id, tool, args, content string) conversation.ChatMessage {
	return conversation.ChatMessage{InternalID: id, Role: conversation.RoleTool, ToolName: tool, ToolArgs: args,
		ToolStatus: conversation.ToolStatusSuccess, ToolPreviewPhase: conversation.ToolPreviewDone, Content: content}
}

func edit(id, path string, added, removed int) conversation.ChatMessage {
	msg := call(id, "edit_file", path, "```diff\n--- a/"+path+"\n+++ b/"+path+"\n@@ -1 +1 @@\n-old "+id+"\n+new "+id+"\n```")
	msg.ToolLivedAdded, msg.ToolLivedRemoved = added, removed
	return msg
}

func run(id, command string, exit int) conversation.ChatMessage {
	msg := call(id, "exec_command", command, fmt.Sprintf(`{"wall_time_seconds":0.1,"exit_code":%d,"output":"output of %s"}`, exit, id))
	msg.ToolCommand = command
	return msg
}

// A turn in progress shows the texts of the agent and one line for the work
// between them. The line opens to its calls, and a call to its evidence.
func TestBriefWorkIsOneLineThatOpens(t *testing.T) {
	c := newBriefChat(t)
	c.r.SetWorking(true)
	c.add(user("u", "Fix the server"), reply("a1", "I look at the server."),
		call("r1", "read_file", "server.go", "package main"), call("r2", "read_file", "routes.go", "package main"),
		edit("e1", "server.go", 12, 3), edit("e2", "server.go", 4, 1), run("c1", "go test ./...", 1), run("c2", "go vet ./...", 0),
		reply("a2", "The tests run now."))

	c.shows([]string{"Fix the server", "I look at the server.", "The tests run now.",
		"● Edited server.go +16 -4, ran 2 commands, read 2 files · 1 failed " + ui.DisclosureGlyph(c.r.Tokens(), false)},
		[]string{"new e1", "go vet", "routes.go", "package main", "Crude model-a"})

	c.r.ToggleDisclosure("activity:r1")
	c.shows([]string{"Read routes.go", "Edited server.go +12 -3", "Command failed go test ./...", "Ran go vet ./..."}, []string{"new e1", "output of c1"})
	c.r.ToggleDisclosure("e1")
	c.r.ToggleDisclosure("c1")
	c.shows([]string{"new e1", "output of c1"}, []string{"new e2", "output of c2"})

	// Closing the line closes what was open inside.
	c.r.ToggleDisclosure("activity:r1")
	c.shows([]string{"read 2 files"}, []string{"new e1", "output of c1", "routes.go"})
	c.r.ToggleDisclosure("activity:r1")
	c.shows([]string{"routes.go"}, []string{"new e1"})
}

// running is msg before it has ended.
func running(msg conversation.ChatMessage) conversation.ChatMessage {
	msg.ToolStatus, msg.ToolPreviewPhase, msg.Content = conversation.ToolStatusCalling, conversation.ToolPreviewStreaming, ""
	return msg
}

// The chat shows the call that runs, where its result will be. A single call
// needs no summary; it is its own line.
func TestBriefSingleCallIsItsOwnLine(t *testing.T) {
	c := newBriefChat(t)
	c.r.SetWorking(true)
	c.add(user("u", "Test it"), running(run("c1", "go test ./...", 0)))
	c.shows([]string{"Running go test ./..."}, nil)
	if got := c.rowIDs(); !slices.Equal(got, []string{"u", "c1"}) {
		t.Fatalf("rows %v, want the prompt and its call", got)
	}
	c.messages[1] = run("c1", "go test ./...", 0)
	c.messages[1].Time = c.clock
	c.add()
	c.shows([]string{"Ran go test ./..."}, []string{"output of c1"})
	c.r.ToggleDisclosure("c1")
	c.shows([]string{"output of c1"}, nil)
}

// While the agent works, the line of the newest work has one more row: the call
// that runs, or the one that just ended. It keeps its height between two calls
// and gives the row back when the agent writes.
func TestBriefNamesTheCallInProgressBelowTheWork(t *testing.T) {
	c := newBriefChat(t)
	c.r.SetWorking(true)
	work := func() []string {
		c.text()
		rows, _, _ := c.r.ExportMessageRows(100)
		for _, row := range rows {
			if row.ID == "activity:r1" {
				lines := slices.Clone(row.Lines[1:])
				for i := range lines {
					lines[i] = strings.TrimRight(strings.TrimSuffix(strings.Replace(lines[i], "○", "●", 1), ui.DisclosureGlyph(c.r.Tokens(), false)), " ")
				}
				return lines
			}
		}
		t.Fatalf("no line of work in %v", c.rowIDs())
		return nil
	}
	want := func(lines ...string) {
		t.Helper()
		if got := work(); !slices.Equal(got, lines) {
			t.Fatalf("the work reads %q, want %q", got, lines)
		}
	}
	replace := func(id string, msg conversation.ChatMessage) {
		for i := range c.messages {
			if c.messages[i].InternalID == id {
				msg.Time = c.messages[i].Time
				c.messages[i] = msg
			}
		}
		c.add()
	}
	c.add(user("u", "Fix it"), running(call("r1", "read_file", "server.go", "x")), running(call("r2", "read_file", "routes.go", "x")))
	want("● Reading routes.go · 1 more")
	replace("r1", call("r1", "read_file", "server.go", "x"))
	want("● Read server.go", "  └ Reading routes.go")
	replace("r2", call("r2", "read_file", "routes.go", "x"))
	want("● Read 2 files", "  └ Read routes.go")
	c.add(running(run("c1", "go test ./...", 0)))
	want("● Read 2 files", "  └ Running go test ./...")
	replace("c1", run("c1", "go test ./...", 1))
	want("● Ran 1 command, read 2 files · 1 failed", "  └ Command failed go test ./...")
	c.add(reply("a", "The test needs a port."))
	want("● Ran 1 command, read 2 files · 1 failed")
}

// A refused or failed edit changed nothing, so no line says that it did.
func TestBriefNeverClaimsAnEditThatDidNotHappen(t *testing.T) {
	c := newBriefChat(t)
	c.r.SetWorking(true)
	denied, failed := edit("e1", "server.go", 2, 1), edit("e2", "server.go", 4, 4)
	denied.ToolStatus, denied.PermTag, denied.ToolOutcome.State, denied.Content = conversation.ToolStatusError, "denied", toolresult.Denied, "The person refused it."
	failed.ToolStatus, failed.ToolOutcome.State, failed.Content = conversation.ToolStatusError, toolresult.Failed, "Error: no match"
	c.add(user("u", "Fix it"), reply("a1", "I change the port."), denied, failed, run("c1", "go test ./...", 0), reply("a2", "I could not change it."))
	c.shows([]string{"● Tried 2 edits, ran 1 command · 1 failed · 1 denied"}, []string{"Edited", "+2", "+4"})
	c.r.SetWorking(false)
	c.shows([]string{"● Worked for 50s "}, []string{"dited", "+2", "+4"})
}

// When a turn ends, its work folds into one line above the answer. The line
// opens in place. The next turn leaves it as it is.
func TestBriefFinishedTurnFolds(t *testing.T) {
	c := newBriefChat(t)
	c.r.SetWorking(true)
	c.add(user("u1", "Fix the server"), reply("a1", "I look at the server."), call("r1", "read_file", "server.go", "package main"),
		reply("a2", "I change it."), edit("e1", "server.go", 12, 3), run("c1", "go test ./...", 0), reply("a3", "The server works."))
	c.shows([]string{"I look at the server.", "I change it.", "The server works."}, []string{"Worked for"})

	c.r.SetWorking(false)
	c.shows([]string{"Fix the server", "● Worked for 1m 00s, edited server.go +12 -3 " + ui.DisclosureGlyph(c.r.Tokens(), false), "The server works."},
		[]string{"I look at the server.", "I change it."})
	if got, want := c.rowIDs(), []string{"u1", "turn:a3", "a3"}; !slices.Equal(got, want) {
		t.Fatalf("rows %v, want %v", got, want)
	}

	c.r.ToggleDisclosure("turn:a3")
	c.shows([]string{"Worked for", "I look at the server.", "I change it.", "Read server.go", "Edited server.go +12 -3, ran 1 command"}, []string{"new e1"})

	c.r.SetWorking(true)
	c.add(user("u2", "Now the client"), reply("b1", "I look at the client."), call("r2", "read_file", "client.go", "package main"))
	c.shows([]string{"I look at the server.", "I look at the client.", "Read client.go"}, nil)
	c.r.ToggleDisclosure("turn:a3")
	c.shows([]string{"Worked for 1m 00s", "I look at the client."}, []string{"I look at the server."})
}

// The person who reads back in a turn keeps it under their eyes when it ends.
func TestBriefTurnStaysOpenForItsReader(t *testing.T) {
	c := newBriefChat(t)
	c.r.SetWorking(true)
	c.add(user("u", "Fix it"), reply("a1", strings.Repeat("A long text.\n\n", 30)), run("c1", "go test ./...", 0), reply("a2", "Done."))
	c.text()
	c.scroll.SetAutoScroll(false)
	c.scroll.ScrollTo(3)
	c.r.SetWorking(false)
	c.shows([]string{"A long text."}, []string{"Worked for"})
	c.scroll.SetAutoScroll(true)
	c.r.SetWorking(false)
	c.shows([]string{"Worked for", "Done."}, []string{"A long text."})
}

// What the person must see stays outside the folds: their messages, their
// answers and errors. A turn without an answer keeps its last text.
func TestBriefKeepsWhatMatters(t *testing.T) {
	c := newBriefChat(t)
	question := call("q", "question", "", "Q1: Which database?\nA1: SQLite")
	c.add(user("u1", "Build it"), reply("a1", "I have a question."), call("r1", "read_file", "a.go", "x"), question,
		reply("a2", "SQLite it is."), edit("e1", "db.go", 9, 0), conversation.ChatMessage{InternalID: "err", Role: conversation.RoleError, Content: "provider failed"},
		user("u2", "Go on"), reply("b1", "I continue."), run("c1", "go build", 0))
	c.shows([]string{"Build it", "Which database?", "SQLite", "SQLite it is.", "Edited db.go +9", "Turn failed", "Go on", "I continue.", "Ran go build"}, nil)
}

// The person asks something while the agent works. The answer stays when the
// turn folds; the progress texts after it do not.
func TestBriefKeepsTheAnswerToANote(t *testing.T) {
	c := newBriefChat(t)
	c.r.SetWorking(true)
	note := user("n1", "Why this port?")
	note.Origin = provider.OriginHumanSteering
	c.add(user("u1", "Fix the server"), reply("a1", "I look at the server."), call("r1", "read_file", "server.go", "x"), note,
		call("r2", "read_file", "ports.go", "x"), reply("a2", "The proxy owns the other one."), edit("e1", "server.go", 2, 1),
		reply("a3", "I test it now."), run("c1", "go test ./...", 0), reply("a4", "The server works."))
	c.r.SetWorking(false)
	c.shows([]string{"Why this port?", "The proxy owns the other one.", "Worked for", "The server works."}, []string{"I test it now."})
	if got, want := c.rowIDs(), []string{"u1", "a1", "r1", "n1", "r2", "a2", "turn:a4", "a4"}; !slices.Equal(got, want) {
		t.Fatalf("rows %v, want %v", got, want)
	}
}

// A reply names its model only where the model changed.
func TestBriefHeaderOnlyWhenTheModelChanges(t *testing.T) {
	c := newBriefChat(t)
	other := reply("a2", "Second.")
	other.ModelID = "model-b"
	c.add(user("u1", "One"), reply("a1", "First."), user("u2", "Two"), other)
	c.shows([]string{"▎ One  03/04 10:00", "model-b"}, []string{"model-a"})
}

// A line that opens at the end of the chat stays under the finger: its rows
// come into view and the chat stops following. Closing it follows again.
func TestBriefOpenedLineStaysInView(t *testing.T) {
	c := newBriefChat(t)
	for i := range 10 {
		c.add(user(fmt.Sprint("u", i), "Prompt"), reply(fmt.Sprint("b", i), "Answer"))
	}
	c.r.SetWorking(true)
	c.add(user("last", "Read them"))
	for i := range 12 {
		c.add(call(fmt.Sprint("r", i), "read_file", fmt.Sprintf("file%02d.go", i), strings.Repeat("line\n", 60)))
	}
	line := func(id string) int { return c.r.vl.LineOfItem(c.r.vl.byID[id]) + 1 - c.scroll.Offset() }
	c.text()
	if !c.scroll.AutoScroll() || line("activity:r0") != 18 {
		t.Fatalf("the line starts on row %d", line("activity:r0"))
	}
	c.r.ToggleDisclosure("activity:r0")
	c.text()
	if got := line("activity:r0"); got != 7 || c.scroll.AutoScroll() {
		t.Fatalf("the open line is on row %d, following %v; want its 12 calls below it", got, c.scroll.AutoScroll())
	}
	// A body taller than the view starts at the line, not at its end.
	c.r.ToggleDisclosure("r0")
	c.text()
	if got := line("activity:r0"); got < 0 || got > 1 {
		t.Fatalf("the line of a long body is on row %d", got)
	}
	c.r.ToggleDisclosure("activity:r0")
	c.text()
	if got := line("activity:r0"); got != 18 || !c.scroll.AutoScroll() {
		t.Fatalf("the closed line is on row %d, following %v", got, c.scroll.AutoScroll())
	}
}

// Both views are the same conversation: a switch changes no message, keeps
// what the person opened and keeps their place.
func TestBriefSwitchKeepsPlaceAndOpenRows(t *testing.T) {
	c := newBriefChat(t)
	for i := range 40 {
		c.add(user(fmt.Sprint("u", i), fmt.Sprint("Prompt ", i)), reply(fmt.Sprint("a", i), "Working."), edit(fmt.Sprint("e", i), "x.go", 1, 1), reply(fmt.Sprint("b", i), fmt.Sprint("Answer ", i)))
	}
	c.text()
	c.r.ToggleDisclosure("turn:b20")
	c.r.ToggleDisclosure("e20")
	c.text()
	c.scroll.SetAutoScroll(false)
	place := func() string {
		c.text()
		index, _ := c.r.vl.ItemAtLine(c.scroll.Offset())
		return c.r.vl.Item(index).ID
	}
	c.scroll.ScrollTo(c.r.vl.LineOfItem(c.r.vl.byID["u20"]))
	if got := place(); got != "u20" {
		t.Fatalf("the reader is at %q", got)
	}
	c.r.SetBrief(false)
	if got := place(); got != "u20" {
		t.Fatalf("the full view shows %q first, want u20", got)
	}
	c.shows([]string{"new e3", "new e20"}, []string{"Worked for"})
	c.r.SetBrief(true)
	if got := place(); got != "u20" {
		t.Fatalf("the compact view shows %q first, want u20", got)
	}
	c.shows([]string{"new e20"}, []string{"new e3"})
}

// The compact view built live and the one built from history are the same.
func TestBriefLiveAndReopenedAgree(t *testing.T) {
	live := newBriefChat(t)
	script := []conversation.ChatMessage{
		user("u1", "One"), reply("a1", "Reading."), call("r1", "read_file", "a.go", "x"), call("g1", "grep_files", "needle", "2 matches"),
		reply("a2", "Editing."), edit("e1", "a.go", 2, 1), reply("a3", "Done one."),
		user("u2", "Two"), run("c1", "make", 2), reply("b1", "Again."), run("c2", "make", 0), reply("b2", "Done two."),
	}
	for i, msg := range script {
		msg.TurnGeneration = 1
		if i >= 7 {
			msg.TurnGeneration = 2
		}
		live.r.SetWorking(true)
		live.add(msg)
		live.text()
		if msg.InternalID == "a3" || msg.InternalID == "b2" {
			live.r.SetWorking(false)
		}
	}
	reopened := newBriefChat(t)
	reopened.r.SyncMessages(live.messages, 1, 0)
	if got, want := reopened.text(), live.text(); got != want {
		t.Fatalf("reopened:\n%s\n\nlive:\n%s", got, want)
	}
}

// Work that another agent sends is one line until it is opened.
func TestBriefPeerMessageOpens(t *testing.T) {
	c := newBriefChat(t)
	report := conversation.ChatMessage{InternalID: "p", Role: conversation.RoleUser, Content: "The parser is safe.",
		Collaboration: &provider.CollaborationAttribution{Kind: "report_published", SenderID: "n1", SenderName: "Nova"}}
	c.r.SetWorking(true)
	c.add(user("u", "Audit it"), report)
	c.shows([]string{"Report from Nova " + ui.DisclosureGlyph(c.r.Tokens(), false)}, []string{"The parser is safe."})
	c.r.ToggleDisclosure("p")
	c.shows([]string{"Report from Nova " + ui.DisclosureGlyph(c.r.Tokens(), true), "The parser is safe."}, nil)
}

// A search reaches folded text: it opens the messages that match and no
// others, and closes them again, except where the person stopped.
func TestSearchOpensFoldedMatches(t *testing.T) {
	c := newBriefChat(t)
	c.add(user("u1", "Fix the server"), reply("a1", "The cache is stale."), call("r1", "read_file", "cache.go", "x"), call("r2", "read_file", "store.go", "x"), edit("e1", "server.go", 1, 1),
		edit("e2", "client.go", 1, 1), reply("a2", "The server works."), user("u2", "Thanks"), reply("b1", "You are welcome."))
	c.shows(nil, []string{"stale", "cache.go", "new e1"})
	find := func(text string) {
		c.r.SearchFolds(text, func(s string) bool { return strings.Contains(s, text) }, "")
		c.text()
	}
	find("stale")
	c.shows([]string{"Worked for", "The cache is stale."}, []string{"cache.go"})
	find("cache")
	c.shows([]string{"The cache is stale.", "cache.go"}, []string{"new e1", "store.go"})
	find("new e2")
	c.shows([]string{"new e2"}, []string{"stale", "new e1"})
	c.r.SearchFolds("", nil, "e2")
	c.shows([]string{"new e2"}, nil)

	// A closed search leaves nothing else open, and a tap still works.
	find("stale")
	c.r.SearchFolds("", nil, "")
	c.shows([]string{"Worked for"}, []string{"stale", "new e2"})
	c.r.ToggleDisclosure("turn:a2")
	c.shows([]string{"stale"}, nil)
}

// Rows that a search opens or closes above the reader do not move their text.
func TestSearchKeepsTheReadersPlace(t *testing.T) {
	c := newBriefChat(t)
	for i := range 40 {
		c.add(user(fmt.Sprint("u", i), fmt.Sprint("Prompt ", i)), reply(fmt.Sprint("a", i), "The cache is stale."), edit(fmt.Sprint("e", i), "x.go", 1, 1), reply(fmt.Sprint("b", i), fmt.Sprint("Answer ", i)))
	}
	c.text()
	c.scroll.SetAutoScroll(false)
	c.scroll.ScrollTo(c.r.vl.LineOfItem(c.r.vl.byID["b30"]) - 5)
	c.text()
	row := func(id string) int { return c.r.vl.LineOfItem(c.r.vl.byID[id]) - c.scroll.Offset() }
	c.r.SearchFolds("stale", func(s string) bool { return strings.Contains(s, "stale") }, "")
	c.text()
	c.shows([]string{"stale"}, nil)
	if got := row("u30"); got < 0 || got > 5 {
		t.Fatalf("the matches above moved the reader's prompt to row %d", got)
	}
	before := row("a30")
	c.r.SearchFolds("", nil, "a30")
	c.text()
	if got := row("a30"); got != before {
		t.Fatalf("the match where the reader stopped went from row %d to %d", before, got)
	}
}

// In the full view a search reaches the calls that a long run hides.
func TestSearchOpensHiddenCallsOfTheFullView(t *testing.T) {
	c := newBriefChat(t)
	c.r.SetBrief(false)
	c.add(user("u", "Read all"))
	for i := range 30 {
		c.add(call(fmt.Sprint("r", i), "read_file", fmt.Sprintf("file%02d.go", i), "x"))
	}
	c.shows([]string{"hidden", "file29.go"}, []string{"file03.go"})
	c.r.SearchFolds("text", func(s string) bool { return strings.Contains(s, "file03") }, "")
	c.text()
	c.shows([]string{"file03.go"}, []string{"file04.go"})
}

// An earlier page of history comes in as a prepared projection. What the
// person opened stays open, and the turn that runs stays unfolded.
func TestBriefEarlierHistoryKeepsOpenTurns(t *testing.T) {
	c := newBriefChat(t)
	turn := func(i int) []conversation.ChatMessage {
		id := func(kind string) string { return fmt.Sprint(kind, i) }
		return []conversation.ChatMessage{user(id("u"), id("Prompt ")), reply(id("a"), id("Note ")), edit(id("e"), "x.go", 1, 1), reply(id("b"), id("Answer "))}
	}
	c.r.SetWorking(true)
	c.add(turn(5)...)
	c.add(turn(6)...)
	c.r.ToggleDisclosure("turn:b5")
	c.shows([]string{"Note 5", "Note 6"}, nil)

	page := newBriefChat(t)
	page.add(append(turn(4), c.messages...)...)
	page.r.KeepHistoryPresentation(c.r)
	page.shows([]string{"Prompt 4", "Answer 4", "Note 5", "Note 6"}, []string{"Note 4"})
}

// On a phone the scrollbar takes no text, each call has two rows to be
// tapped, and an opened body uses the whole width.
func TestBriefPhoneRowsFitAFinger(t *testing.T) {
	c := newBriefChat(t)
	c.r.SetContentPad(2)
	c.r.SetPhone(true)
	c.r.SetSize(45, 40)
	c.r.SetWorking(true)
	long := strings.Repeat("word ", 40)
	c.add(user("u", "Go"), call("r1", "read_file", "a.go", "x"), run("c1", "make", 0), call("g1", "grep_files", "needle", long))
	c.r.ToggleDisclosure("activity:r1")
	c.r.ToggleDisclosure("g1")
	rows, _, _ := c.r.ExportMessageRows(41)
	work := rows[len(rows)-1]
	targets := map[string]int{}
	for _, id := range work.LeafToggles {
		targets[id]++
	}
	if targets["r1"] != 2 || targets["c1"] != 2 {
		t.Fatalf("the calls have %v rows to tap, want 2 each:\n%s", targets, strings.Join(work.Lines, "\n"))
	}
	widest := 0
	for _, line := range work.Lines {
		widest = max(widest, len([]rune(line)))
	}
	if widest > 41 || widest < 38 || c.r.ScrollbarWidth() != 0 {
		t.Fatalf("the opened body is %d columns wide on 41:\n%s", widest, strings.Join(work.Lines, "\n"))
	}
}

// A jump to a command opens the turn and the line that hide it, and shows it.
func TestBriefJumpToCommandOpensItsTurn(t *testing.T) {
	c := newBriefChat(t)
	messages, execution := commandRevealFixture(100)
	c.add(messages...)
	c.shows([]string{"Worked for 33m 00s"}, []string{"build-50"})
	id, ok := c.r.RevealCommand(execution)
	if !ok || id != "command-50" {
		t.Fatalf("the jump went to %q, %v", id, ok)
	}
	c.shows([]string{"build-50"}, nil)
	line := c.r.vl.LineOfItem(c.r.vl.byID[id])
	if top := c.scroll.Offset(); line < top || line >= top+20 {
		t.Fatalf("the command is on line %d, the view starts at %d", line, top)
	}
}

// The sentence fits a phone: the least important work goes first, and a failure
// stays. A finished turn says how long it took and what it changed.
func TestBriefSummaryFitsNarrowRows(t *testing.T) {
	s := workSummary{failed: 1, parts: []workPart{
		{kind: workEdit, full: "Edited server.go", short: "Edited 1 file", added: 145, removed: 30},
		{kind: workRun, full: "Ran 12 commands", short: "Ran 12 commands"},
		{kind: workRead, full: "Read 21 files", short: "Read 21 files"},
	}}
	for width := 20; width <= 120; width++ {
		spans := s.spans(width)
		text := PaintLine{Spans: spans}.PlainText()
		if spansWidth(spans) > width {
			t.Fatalf("%d cells hold %q", width, text)
		}
		if !strings.Contains(text, "1 failed") {
			t.Fatalf("at %d cells the failure is gone: %q", width, text)
		}
	}
	says := func(width int, want string) {
		t.Helper()
		if got := (PaintLine{Spans: s.spans(width)}).PlainText(); got != want {
			t.Fatalf("%d cells say %q, want %q", width, got, want)
		}
	}
	says(120, "Edited server.go +145 -30, ran 12 commands, read 21 files · 1 failed")
	says(66, "Edited 1 file +145 -30, ran 12 commands, read 21 files · 1 failed")
	says(52, "Edited 1 file +145 -30, ran 12 commands · 1 failed")
	s.worked = 192 * time.Second
	says(120, "Worked for 3m 12s, edited server.go +145 -30")
	says(30, "Worked for 3m 12s")
}

// denseBrief is a long conversation: turns with texts, reads, edits and
// commands.
func denseBrief(turns int) []conversation.ChatMessage {
	var messages []conversation.ChatMessage
	output := strings.Repeat("a line of output\\n", 40)
	for i := range turns {
		id := func(kind string) string { return fmt.Sprint(kind, i) }
		messages = append(messages, user(id("u"), "Please change the next part."), reply(id("a"), "I read the code first."))
		for j := range 8 {
			messages = append(messages, call(fmt.Sprint("r", i, "-", j), "read_file", fmt.Sprintf("src/file%d.go", j), strings.Repeat("source line\n", 40)))
		}
		messages = append(messages, reply(id("b"), "Now I change it."), edit(id("e"), "src/file1.go", 10, 2))
		command := run(id("c"), "go test ./...", i%5)
		command.Content = strings.Replace(command.Content, "output of", output, 1)
		messages = append(messages, command, reply(id("z"), "The part is done."))
	}
	for i := range messages {
		messages[i].Time = time.Unix(int64(i)*3, 0)
	}
	return messages
}

// BenchmarkBriefStream is one streamed token and its frame at the end of a
// conversation of 14 000 messages.
func BenchmarkBriefStream(b *testing.B) {
	for _, brief := range []bool{false, true} {
		b.Run(map[bool]string{false: "full", true: "compact"}[brief], func(b *testing.B) {
			r := newActivityRenderer()
			scroll := ui.NewScrollModel()
			scroll.SetAutoScroll(true)
			r.BindScroll(scroll)
			r.SetBrief(brief)
			messages := append(denseBrief(1000), user("last", "One more"), call("lr", "read_file", "x.go", "x"), reply("live", "Text"))
			r.SetWorking(true)
			r.SetStreaming(true)
			r.SyncMessages(messages, 1, 0)
			for range 400 {
				r.ExportMessageRowsSnapshot(100)
			}
			live := messages[len(messages)-1]
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				live.Content = "Text " + strings.Repeat("word ", i%200)
				if !r.SyncChanges([]conversation.ChatMessage{live}, nil, nil, uint64(i+2), 0) {
					b.Fatal("the change was refused")
				}
				r.ExportMessageRowsSnapshot(100)
			}
		})
	}
}

// BenchmarkBriefSwitch is the first frame after a switch to the compact view.
func BenchmarkBriefSwitch(b *testing.B) {
	r := newActivityRenderer()
	// Each frame may render offscreen rows for 4 ms. A clock that moves
	// 20 µs a step gives every machine the same frame, so the gate measures
	// allocations and not the speed of the runner.
	r.MaterializeClock = steppingClock(20 * time.Microsecond)
	r.SyncMessages(denseBrief(1000), 1, 0)
	r.ExportMessageRowsSnapshot(100)
	b.ReportAllocs()
	for b.Loop() {
		r.SetBrief(false)
		r.SetBrief(true)
		r.ExportMessageRowsSnapshot(100)
	}
}

// BenchmarkBriefToggleTurn opens and closes an old turn, with both frames.
func BenchmarkBriefToggleTurn(b *testing.B) {
	r := newActivityRenderer()
	r.SetBrief(true)
	r.SyncMessages(denseBrief(1000), 1, 0)
	for range 400 {
		r.ExportMessageRowsSnapshot(100)
	}
	b.ReportAllocs()
	for b.Loop() {
		r.ToggleDisclosure("turn:z10")
		r.ExportMessageRowsSnapshot(100)
	}
}

// BenchmarkBriefCall is one call that starts and settles at the end of a long
// conversation, with a frame for each step.
func BenchmarkBriefCall(b *testing.B) {
	for _, brief := range []bool{false, true} {
		b.Run(map[bool]string{false: "full", true: "compact"}[brief], func(b *testing.B) {
			r := newActivityRenderer()
			scroll := ui.NewScrollModel()
			scroll.SetAutoScroll(true)
			r.BindScroll(scroll)
			r.SetBrief(brief)
			messages := append(denseBrief(1000), user("last", "One more"), reply("say", "I read on."))
			r.SetWorking(true)
			r.SetStreaming(true)
			r.SyncMessages(messages, 1, 0)
			for range 400 {
				r.ExportMessageRowsSnapshot(100)
			}
			b.ReportAllocs()
			b.ResetTimer()
			order := make([]string, 0, len(messages)+b.N)
			for i := range messages {
				order = append(order, messages[i].InternalID)
			}
			for i := 0; i < b.N; i++ {
				done := call(fmt.Sprint("live", i), "read_file", "x.go", "x")
				running := done
				running.ToolStatus, running.ToolPreviewPhase, running.Content = conversation.ToolStatusCalling, conversation.ToolPreviewStreaming, ""
				order = append(order, done.InternalID)
				if !r.SyncChanges([]conversation.ChatMessage{running}, nil, order, uint64(2*i+2), 0) {
					b.Fatal("the call was refused")
				}
				r.ExportMessageRowsSnapshot(100)
				if !r.SyncChanges([]conversation.ChatMessage{done}, nil, nil, uint64(2*i+3), 0) {
					b.Fatal("the result was refused")
				}
				r.ExportMessageRowsSnapshot(100)
			}
		})
	}
}

// While a turn runs, its texts have no time and no buttons. The answer gets
// them when the turn ends, and the question always has them.
func TestBriefActionsWaitForTheAnswer(t *testing.T) {
	c := newBriefChat(t)
	c.r.SetMessageActions("agent", false, "", false, false)
	c.r.SetWorking(true)
	c.add(user("q0", "Before"), reply("a0", "Old answer."), user("q", "Fix it"), reply("a1", "I look first."), run("r1", "ls", 0), reply("a2", "Done now."))
	actions := func() map[string]bool {
		rows, _, _ := c.r.ExportMessageRows(100)
		out := map[string]bool{}
		for _, row := range rows {
			for _, line := range row.Native {
				for _, span := range line.Spans {
					if span.Action != nil && span.Action.ID == CopyMessageActionID {
						out[strings.TrimPrefix(span.Action.Payload.(string), "agent\x00")] = true
					}
				}
			}
		}
		return out
	}
	if got := actions(); !maps.Equal(got, map[string]bool{"q0": true, "a0": true, "q": true}) {
		t.Fatalf("while it works: %v", got)
	}
	c.r.SetWorking(false)
	if got := actions(); !maps.Equal(got, map[string]bool{"q0": true, "a0": true, "q": true, "a2": true}) {
		t.Fatalf("after the turn: %v", got)
	}
}

// Calls of MCP servers are work like other calls, with a name for a person.
func TestBriefNamesMCPCalls(t *testing.T) {
	c := newBriefChat(t)
	c.r.SetWorking(true)
	c.add(user("q", "Look"), reply("a", "First."), call("m1", "mcp__browser__open_page", "", "ok"), call("m2", "mcp__browser__read_console", "", "ok"), call("m3", "mcp__browser__open_page", "", "ok"))
	c.shows([]string{"Made 3 MCP calls"}, []string{"mcp__", "Used 3 tools"})
}
