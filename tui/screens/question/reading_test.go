package question

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	"github.com/charmbracelet/x/ansi"
)

func questionHost(t *testing.T, items []Item, width, height int) (*Screen, *ui.Host) {
	t.Helper()
	return themedQuestionHost(t, theme.DefaultDark(), items, width, height)
}

func themedQuestionHost(t *testing.T, th *theme.Theme, items []Item, width, height int) (*Screen, *ui.Host) {
	t.Helper()
	screen := New(th)
	raw, err := json.Marshal(items)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := screen.ResetWithError(string(raw)); err != nil {
		t.Fatal(err)
	}
	host := ui.NewHost(th, screen)
	host.Resize(width, height)
	host.Layout()
	host.Focus(screen.InitialFocus())
	return screen, host
}

func paintQuestion(host *ui.Host, width, height int) *surface.CellBuffer {
	buf := surface.NewCellBuffer(width, height)
	host.Paint(buf)
	return buf
}

func TestQuestionRailDividerResizesAnswerPane(t *testing.T) {
	s, host := questionHost(t, []Item{
		{Question: "How should this work?", Options: []string{"Keep the draft", "Start over"}},
		{Question: "Which terminal?"},
	}, 100, 18)
	x := s.paneX // one column after the divider
	host.Handle(tea.MouseClickMsg{X: x - 2, Y: 2, Button: tea.MouseLeft})
	host.Handle(tea.MouseReleaseMsg{X: x + 8, Y: 2, Button: tea.MouseLeft})
	host.Layout()
	if s.paneX != x+10 || s.Current() != 0 {
		t.Fatalf("drag did not resize the answer pane without changing question: x=%d current=%d", s.paneX, s.Current())
	}
	host.Resize(60, 18)
	host.Layout()
	if s.paneX != 0 || host.Component(RailDividerID) != nil {
		t.Fatal("narrow question still mounts the hidden rail divider")
	}
	host.Resize(100, 18)
	host.Layout()
	if s.paneX != x+10 {
		t.Fatal("responsive layout lost the question rail width")
	}
}

func clickQuestionText(t *testing.T, host *ui.Host, width, height int, text string) ui.EventResult {
	t.Helper()
	buf := paintQuestion(host, width, height)
	x, y, ok := bufferFind(buf, text)
	if !ok {
		t.Fatalf("missing target %q:\n%s", text, bufferText(buf))
	}
	result := host.Handle(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
	if release := host.Handle(tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseLeft}); release.Cmd != nil {
		t.Fatal("release repeated a question action")
	}
	return result
}

func TestQuestionLongContentIsFullyReachableAndBounded(t *testing.T) {
	for _, width := range []int{24, 48, 80, 160} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			// Source markers are independent of the wrapping implementation.
			question := "QUESTION_BEGIN\n" + strings.Repeat("Readable question body with deliberate paragraphs.\n", 250) + "QUESTION_END"
			option := "OPTION_BEGIN " + strings.Repeat("continuous-answer-word-", 150) + " OPTION_END"
			screen, host := questionHost(t, []Item{{Question: question, Options: []string{option, "Short choice"}}}, width, 12)
			seen := map[string]bool{}
			scroll := screen.options.Scroll()
			for offset := 0; offset <= scroll.MaxOffset(); offset++ {
				scroll.ScrollTo(offset)
				buf := paintQuestion(host, width, 12)
				text := bufferText(buf)
				for _, marker := range []string{"QUESTION_BEGIN", "QUESTION_END", "OPTION_BEGIN", "OPTION_END", "Short choice", "Type your own answer"} {
					seen[marker] = seen[marker] || strings.Contains(text, marker)
				}
				if !bufferContains(buf, "Review") || !bufferContains(buf, "Cancel") {
					t.Fatalf("scroll displaced pinned actions:\n%s", text)
				}
				// Every visible source row stays strictly above the input/hint/actions.
				for y := screen.actions.Bounds().Y; y < 12; y++ {
					for x := range width {
						if buf.Get(x, y).Char == 'Q' {
							t.Fatal("question painted into the action bar")
						}
					}
				}
			}
			for marker, found := range seen {
				if !found {
					t.Errorf("full content never reachable: %s", marker)
				}
			}
			// Repainting/layout must not snap a user's read position back to a choice.
			scroll.ScrollTo(7)
			host.MarkLayout()
			host.Layout()
			if scroll.Offset() != 7 {
				t.Fatal("unchanged layout reset explicit reading scroll")
			}
		})
	}
}

func TestQuestionWrappedChoiceContinuationHitsExactAnswer(t *testing.T) {
	answer := "Alpha option is deliberately long enough to span multiple lines, with a unique CONTINUATION marker."
	screen, host := questionHost(t, []Item{{Question: "Choose?", Options: []string{answer, "Beta"}}}, 48, 12)
	scroll := screen.options.Scroll()
	var x, y int
	found := false
	for offset := 0; offset <= scroll.MaxOffset(); offset++ {
		scroll.ScrollTo(offset)
		x, y, found = bufferFind(paintQuestion(host, 48, 12), "CONTINUATION")
		if found {
			break
		}
	}
	if !found {
		t.Fatal("wrapped choice continuation never painted")
	}
	result := host.Handle(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
	if result.Cmd != nil || !screen.Reviewing() || screen.Answer(0) != answer {
		t.Fatal("continuation click did not retain exact answer for review")
	}
	if result := host.Handle(tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseLeft}); result.Cmd != nil || !screen.Reviewing() {
		t.Fatal("release submitted or left review")
	}
}

func TestQuestionReviewIsMandatoryEditableAndComplete(t *testing.T) {
	screen, host := questionHost(t, []Item{
		{Header: "First", Question: "FIRST_QUESTION", Options: []string{"Alpha", "Beta"}},
		{Header: "Second", Question: "SECOND_QUESTION"},
	}, 90, 16)
	if res := screen.HandleAction(ui.EventContext{}, ui.Action{ID: "question.submit"}); res.Cmd != nil {
		t.Fatal("unanswered form submitted outside review")
	}
	clickQuestionText(t, host, 90, 16, "Alpha")
	answer := "ANSWER_BEGIN\n" + strings.Repeat("long answer body with preserved lines\n", 100) + "ANSWER_END"
	host.Handle(tea.PasteMsg{Content: answer})
	result := clickQuestionText(t, host, 90, 16, "Review answers")
	if result.Cmd != nil || !screen.Reviewing() {
		t.Fatal("last answer submitted instead of reviewing")
	}
	seen := map[string]bool{}
	for offset := 0; offset <= screen.options.Scroll().MaxOffset(); offset++ {
		screen.options.Scroll().ScrollTo(offset)
		text := bufferText(paintQuestion(host, 90, 16))
		for _, marker := range []string{"FIRST_QUESTION", "SECOND_QUESTION", "Alpha", "ANSWER_BEGIN", "ANSWER_END"} {
			seen[marker] = seen[marker] || strings.Contains(text, marker)
		}
	}
	for marker, ok := range seen {
		if !ok {
			t.Errorf("review lost %q", marker)
		}
	}
	screen.options.Scroll().ScrollTo(0)
	clickQuestionText(t, host, 90, 16, "1. First")
	if screen.Reviewing() || screen.Current() != 0 {
		t.Fatal("review did not open the chosen question for correction")
	}
	clickQuestionText(t, host, 90, 16, "Beta")
	if !screen.Reviewing() || screen.Answer(0) != "Beta" || screen.Answer(1) != answer {
		t.Fatal("correction did not return to review with other answers intact")
	}
	result = submitReview(t, host, screen)
	msg := result.Cmd().(ResultMsg)
	if msg.Result.Answers["1"] != "Beta" || msg.Result.Answers["2"] != answer || msg.Result.Questions["2"] != "SECOND_QUESTION" {
		t.Fatalf("reviewed result drifted: %+v", msg.Result)
	}
}

func TestQuestionArrowPathAfterPointer(t *testing.T) {
	for _, width := range []int{118, 36} {
		s, h := questionHost(t, []Item{{Question: "Use the primary monitor?", Options: []string{"Yes", "No"}}}, width, 16)
		key := func(code rune, want ui.ComponentID) {
			t.Helper()
			h.Handle(tea.KeyPressMsg{Code: code})
			h.Layout()
			if got := h.Focused(); got != want {
				t.Fatalf("width %d key %d: focus %s, want %s", width, code, got, want)
			}
		}
		key(tea.KeyEnter, OptionsID)
		key(tea.KeyEnter, OptionsID) // edit the answer
		r, _ := h.ScreenRect(OptionsID)
		y := r.Y + s.options.ItemStartRow(2)
		h.Handle(tea.MouseMotionMsg{X: r.X + 2, Y: y})
		key(tea.KeyDown, OptionsID)
		key(tea.KeyDown, InputID)
		buf := paintQuestion(h, width, 16)
		for _, row := range []int{y, y + 1} {
			if buf.Get(r.X+2, row).BG != s.tokens.Color(ui.ColorBg) {
				t.Errorf("stale choice focus while typing at width %d, row %d", width, row)
			}
		}
		key(tea.KeyDown, ActionsID)
		key(tea.KeyDown, ActionsID)
		key(tea.KeyUp, InputID)
		key(tea.KeyUp, OptionsID)
		if s.options.SelectedIndex() != 3 || s.Answer(0) != "Yes" {
			t.Fatal("arrows changed the answer or skipped a choice")
		}
	}
}

func TestQuestionArrowScrollOnlyRevealsNextRow(t *testing.T) {
	s, h := questionHost(t, []Item{{Question: "Pick one", Options: []string{"A", "B", "C", "D", "E", "F", "G", "H"}}}, 42, 10)
	for range 6 {
		before := s.options.Scroll().Offset()
		h.Handle(tea.KeyPressMsg{Code: tea.KeyDown})
		h.Layout()
		if after := s.options.Scroll().Offset(); after-before > 1 {
			t.Fatalf("one Down jumped from %d to %d", before, after)
		}
	}
}

func TestQuestionReviewArrowsReachSubmit(t *testing.T) {
	for _, tc := range []struct {
		name          string
		width, height int
		floating      bool
	}{
		{"deck", 100, 18, false},
		{"narrow window", 32, 10, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, host := questionHost(t, []Item{
				{Question: "Which release?", Options: []string{"Stable", "Preview"}},
				{Question: "When?", Options: []string{"Today", "Tomorrow"}},
			}, tc.width, tc.height)
			s.SetFloating(tc.floating)
			key := func(code rune) ui.EventResult {
				result := host.Handle(tea.KeyPressMsg{Code: code})
				host.Layout()
				return result
			}
			key(tea.KeyEnter)
			key(tea.KeyEnter)
			if !s.Reviewing() || !bufferContains(paintQuestion(host, tc.width, tc.height), "Submit") {
				t.Fatal("last answer did not open review with Submit visible")
			}
			key(tea.KeyDown)
			if host.Focused() != OptionsID {
				t.Fatal("Down skipped the second review answer")
			}
			key(tea.KeyDown)
			if host.Focused() != ActionsID {
				t.Fatalf("Down after the last answer left focus on %s", host.Focused())
			}
			key(tea.KeyUp)
			if host.Focused() != OptionsID {
				t.Fatal("Up did not return to the answers")
			}
			key(tea.KeyDown)
			key(tea.KeyRight)
			result := key(tea.KeyEnter)
			if result.Cmd == nil {
				t.Fatal("Down, Right, Enter did not submit the reviewed answers")
			}
			msg, ok := result.Cmd().(ResultMsg)
			if !ok || msg.Target != s || msg.Result.Answers["1"] != "Stable" || msg.Result.Answers["2"] != "Today" {
				t.Fatalf("wrong submission: %+v", msg)
			}
		})
	}
}

func TestQuestionReviewAllowsSkippedAndClearedAnswers(t *testing.T) {
	screen, host := questionHost(t, []Item{{Question: "One"}, {Question: "Two"}}, 80, 12)
	// A human may leave questions unanswered: Next never blocks, and review is
	// the only step that decides what is sent.
	clickQuestionText(t, host, 80, 12, "Next")
	if screen.Current() != 1 {
		t.Fatalf("unanswered question blocked Next at index %d", screen.Current())
	}
	clickQuestionText(t, host, 80, 12, "Review answers")
	if !screen.Reviewing() || !screen.actions.ActionEnabled("question.submit") {
		t.Fatal("unanswered review did not expose a live Submit")
	}
	result := screen.HandleAction(ui.EventContext{}, ui.Action{ID: "question.submit"})
	if result.Cmd == nil {
		t.Fatal("unanswered review could not submit")
	}
	if message := result.Cmd().(ResultMsg); message.Result.Answers["1"] != "" || message.Result.Answers["2"] != "" {
		t.Fatalf("skipped answers drifted: %+v", message.Result)
	}

	// A cleared write-in releases its claim instead of holding the answer.
	clickQuestionText(t, host, 80, 12, "1.")
	host.Handle(tea.PasteMsg{Content: "draft"})
	host.Handle(tea.KeyPressMsg{Code: 'a', Mod: tea.ModCtrl})
	host.Handle(tea.KeyPressMsg{Code: tea.KeyBackspace})
	if screen.Answer(0) != "" || containsCustom(screen.choices[0]) {
		t.Fatalf("cleared answer kept its claim: %q %v", screen.Answer(0), screen.choices[0])
	}
	result = screen.HandleAction(ui.EventContext{}, ui.Action{ID: "question.next"})
	if result.Cmd != nil || !screen.Reviewing() || !screen.actions.ActionEnabled("question.submit") {
		t.Fatal("cleared answer left the review unusable")
	}
}

func TestQuestionReaderUnicodeResizeScrollAndNativeGutter(t *testing.T) {
	text := "你好 👩‍💻 é\n" + strings.Repeat("unicode body ", 80) + "TAIL"
	screen, host := questionHost(t, []Item{{Question: text, Options: []string{"OK"}}}, 80, 12)
	screen.options.Scroll().ScrollTo(3)
	host.Resize(36, 10)
	host.Layout()
	if screen.railVisible || screen.paneX != 0 {
		t.Fatal("narrow layout starved content with the question rail")
	}
	buf := paintQuestion(host, 36, 10)
	if !bufferContains(buf, "Review answers") || !bufferContains(buf, "Cancel") {
		t.Fatalf("narrow actions clipped:\n%s", bufferText(buf))
	}
	host.Focus(OptionsID)
	host.Handle(tea.KeyPressMsg{Code: tea.KeyHome})
	buf = paintQuestion(host, 36, 10)
	if !strings.Contains(bufferText(buf), "你") {
		t.Fatal("unicode question is not readable after resize/home")
	}
	before := screen.options.Scroll().Offset()
	r, _ := host.ScreenRect(OptionsID)
	x, y := r.X+r.W-1, r.Y+r.H-1
	host.Handle(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
	host.Handle(tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseLeft})
	if screen.options.Scroll().Offset() <= before || screen.Answer(0) != "" {
		t.Fatal("native gutter failed to scroll or activated an option")
	}
	host.Resize(100, 18)
	host.Layout()
	if screen.railVisible || screen.options.Scroll().Offset() > screen.options.Scroll().MaxOffset() {
		t.Fatal("one question got a list of questions, or its scroll left the bounds")
	}
}

func TestQuestionTinyBoundsNeverPaintOutsideScreen(t *testing.T) {
	for width := 1; width < 70; width++ {
		for height := range 14 {
			screen, _ := questionHost(t, []Item{{Question: "Long body", Options: []string{"Long answer", "No"}}}, width, height)
			screen.Layout(ui.LayoutContext{}, ui.Rect{X: 3, Y: 2, W: width, H: height})
			buf := surface.NewCellBuffer(width+6, height+4)
			sentinel := cell.NewCell('#', cell.NoColor, cell.NoColor, 0)
			buf.Fill(sentinel)
			ui.PaintTree(screen, buf, 0, 0, ui.PaintContext{})
			for y := 0; y < buf.Height(); y++ {
				for x := 0; x < buf.Width(); x++ {
					if (x < 3 || x >= width+3 || y < 2 || y >= height+2) && buf.Get(x, y).Char != '#' {
						t.Fatalf("paint escaped %dx%d at %d,%d", width, height, x, y)
					}
				}
			}
		}
	}
}

// With several choices the own answer is chosen exactly while it has text, so
// clicking it and typing adds it, and clearing it removes only it.
func TestQuestionMultipleOwnAnswerFollowsItsText(t *testing.T) {
	s, host := questionHost(t, []Item{{Question: "Choose", Options: []string{"Known"}, Multiple: true}}, 80, 14)
	clickQuestionText(t, host, 80, 14, "Known")
	clickQuestionText(t, host, 80, 14, "Type your own answer")
	if host.Focused() != InputID {
		t.Fatalf("clicking the own answer focus=%v", host.Focused())
	}
	host.Handle(tea.PasteMsg{Content: "Written"})
	if s.Answer(0) != "Known, Written" || !bufferContains(paintQuestion(host, 80, 14), "[x] Written") {
		t.Fatalf("typed own answer not chosen: %q", s.Answer(0))
	}
	host.Handle(tea.KeyPressMsg{Code: 'a', Mod: tea.ModCtrl})
	host.Handle(tea.KeyPressMsg{Code: tea.KeyBackspace})
	if s.Answer(0) != "Known" || containsCustom(s.choices[0]) {
		t.Fatalf("cleared own answer stayed chosen: %q", s.Answer(0))
	}
}

func TestQuestionKeyboardMultiSelectCanVisitEveryOptionOnce(t *testing.T) {
	s, host := questionHost(t, []Item{{Question: "Pick several", Options: []string{"Alpha", "Beta", "Gamma"}, Multiple: true}}, 80, 14)
	for index := range 3 {
		if index > 0 {
			host.Handle(tea.KeyPressMsg{Code: tea.KeyDown})
		}
		host.Handle(tea.KeyPressMsg{Code: tea.KeySpace, Text: " "})
		if s.options.SelectedIndex() != index+2 {
			t.Fatal("toggling an option reset keyboard selection to the first answer")
		}
	}
	if s.Answer(0) != "Alpha, Beta, Gamma" {
		t.Fatal("keyboard choices drifted", s.Answer(0))
	}
}

func TestQuestionWidthCalibrationReflowsWithoutChangingSource(t *testing.T) {
	defer ansi.SetTerminalWidthProfile(ansi.TerminalWidthProfile{})
	ansi.SetTerminalWidthProfile(ansi.TerminalWidthProfile{})
	s, host := questionHost(t, []Item{{Question: strings.Repeat("☰ ", 40), Options: []string{"OK"}}}, 48, 12)
	before := s.options.Scroll().Content()
	ansi.SetTerminalWidthProfile(ansi.TerminalWidthProfile{Exact: map[string]int{"☰": 4}})
	s.InvalidateWidthProfile()
	host.MarkLayout()
	host.Layout()
	if s.options.Scroll().Content() <= before || s.items[0].Question != strings.Repeat("☰ ", 40) {
		t.Fatal("calibration kept stale line breaks or changed the question")
	}
}

func TestQuestionMultiToggleKeepsLongChoiceReadingOffset(t *testing.T) {
	long := "Choice " + strings.Repeat("long option body ", 100) + "MARKER"
	s, host := questionHost(t, []Item{{Question: strings.Repeat("question body ", 100), Options: []string{long, "Other"}, Multiple: true}}, 48, 12)
	scroll := s.options.Scroll()
	var x, y int
	found := false
	for offset := 1; offset <= scroll.MaxOffset(); offset++ {
		scroll.ScrollTo(offset)
		x, y, found = bufferFind(paintQuestion(host, 48, 12), "MARKER")
		if found {
			break
		}
	}
	if !found {
		t.Fatal("choice tail not reachable")
	}
	before := scroll.Offset()
	host.Handle(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
	host.Handle(tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseLeft})
	host.Layout()
	if scroll.Offset() != before || s.Answer(0) != long {
		t.Fatalf("toggle reset reading: before=%d after=%d", before, scroll.Offset())
	}
}

func TestQuestionResetAndDismissDoNotKeepPriorReviewOrAnswers(t *testing.T) {
	s, host := questionHost(t, []Item{{Question: "Original", Options: []string{"Yes"}}}, 80, 12)
	host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter})
	if !s.Reviewing() {
		t.Fatal("fixture did not enter review")
	}
	s.Reset(`[{"question":"Replacement","options":["No"]}]`)
	host.MarkLayout()
	text := bufferText(paintQuestion(host, 80, 12))
	if s.Reviewing() || s.Answer(0) != "" || strings.Contains(text, "Original") || !strings.Contains(text, "Replacement") {
		t.Fatal("replacement reused prior review or answers")
	}
	s.Dismiss()
	host.MarkLayout()
	if strings.Contains(bufferText(paintQuestion(host, 80, 12)), "Replacement") || len(s.Children()) != 0 {
		t.Fatal("dismissed request retained painted interactive content")
	}
}

func TestQuestionNarrowEscapeClimbsToActionsBeforeCancelling(t *testing.T) {
	for _, item := range []Item{{Question: "Text only"}, {Question: "Choice", Options: []string{"Yes"}}} {
		s, host := questionHost(t, []Item{item}, 36, 12)
		if result := host.Handle(tea.KeyPressMsg{Code: tea.KeyEsc}); result.Cmd != nil || host.Focused() != ActionsID {
			t.Fatal("narrow answer escaped without first visiting pinned actions")
		}
		result := host.Handle(tea.KeyPressMsg{Code: tea.KeyEsc})
		if result.Cmd == nil {
			t.Fatal("narrow actions trapped Escape without cancelling")
		}
		if message, ok := result.Cmd().(CancelMsg); !ok || message.Target != s {
			t.Fatal("narrow Escape cancelled the wrong request")
		}
	}
}

// The review keeps one blank row after its last answer so the final line is
// never glued to the viewport's bottom edge when the review is scrolled down.
func TestQuestionReviewEndsWithABlankRow(t *testing.T) {
	items := make([]Item, 4)
	for index := range items {
		items[index] = Item{
			Header:   fmt.Sprintf("Section %d", index+1),
			Question: fmt.Sprintf("QUESTION_%d ", index+1) + strings.Repeat("detail ", 20),
			Options:  []string{"Yes", "No"},
		}
	}
	s, host := questionHost(t, items, 60, 10)
	for range items {
		clickQuestionText(t, host, 60, 10, "Yes")
	}
	if !s.Reviewing() {
		t.Fatal("answering every question did not reach the review")
	}
	host.Focus(OptionsID)
	host.Handle(tea.KeyPressMsg{Code: tea.KeyEnd})
	scroll := s.options.Scroll()
	if scroll.MaxOffset() == 0 {
		t.Fatal("fixture review fits in one viewport; no tail to check")
	}
	if scroll.Offset() != scroll.MaxOffset() {
		t.Fatalf("End did not reach the review tail: %d/%d", scroll.Offset(), scroll.MaxOffset())
	}
	buf := paintQuestion(host, 60, 10)
	reader, _ := host.ScreenRect(OptionsID)
	bottom := reader.Y + reader.H - 1
	// The final column is the reader's own scrollbar gutter, not content.
	for x := reader.X; x < reader.X+reader.W-1; x++ {
		if char := buf.Get(x, bottom).Char; char != 0 && char != ' ' {
			t.Fatalf("review last row sticks to the viewport edge:\n%s", bufferText(buf))
		}
	}
}

func TestQuestionManyQuestionsKeepRailAndReviewFullyReachable(t *testing.T) {
	items := make([]Item, 80)
	for index := range items {
		items[index] = Item{Header: fmt.Sprintf("Section %d", index+1), Question: fmt.Sprintf("COMPLETE_QUESTION_%d", index+1)}
	}
	s, host := questionHost(t, items, 120, 16)
	r, ok := host.ScreenRect(RailScrollID)
	if !ok || r.Empty() {
		t.Fatal("many questions have no native rail scrollbar")
	}
	host.Handle(tea.MouseClickMsg{X: r.X, Y: r.Y, Button: tea.MouseLeft})
	host.Handle(tea.MouseMotionMsg{X: r.X, Y: r.Y + r.H - 1, Button: tea.MouseLeft})
	host.Handle(tea.MouseReleaseMsg{X: r.X, Y: r.Y + r.H - 1, Button: tea.MouseLeft})
	clickQuestionText(t, host, 120, 16, "80. Section")
	host.Handle(tea.PasteMsg{Content: "LAST_ANSWER"})
	clickQuestionText(t, host, 120, 16, "Review answers")
	if !s.Reviewing() || !s.actions.ActionEnabled("question.submit") {
		t.Fatal("skipping many questions left the review without a live Submit")
	}
	host.Focus(OptionsID)
	host.Handle(tea.KeyPressMsg{Code: tea.KeyEnd})
	text := bufferText(paintQuestion(host, 120, 16))
	if !strings.Contains(text, "COMPLETE_QUESTION_80") || !strings.Contains(text, "LAST_ANSWER") {
		t.Fatal("large review lost its final complete question/answer")
	}
	host.Handle(tea.KeyPressMsg{Code: tea.KeyHome})
	if !strings.Contains(bufferText(paintQuestion(host, 120, 16)), "COMPLETE_QUESTION_1") {
		t.Fatal("large review cannot return to its first question")
	}
}

func BenchmarkQuestionLongReflow(b *testing.B) {
	text := strings.Repeat("A very long question about deployment choices and safe defaults. ", 1024)
	raw, _ := json.Marshal([]Item{{Question: text, Options: []string{text, "Short"}}})
	s := New(theme.DefaultDark())
	s.Reset(string(raw))

	for i := 0; b.Loop(); i++ {
		s.Layout(ui.LayoutContext{}, ui.Rect{W: 48 + i%2, H: 16})
	}
}

func BenchmarkQuestionLongPaint(b *testing.B) {
	text := strings.Repeat("A very long question about deployment choices and safe defaults. ", 1024)
	raw, _ := json.Marshal([]Item{{Question: text, Options: []string{text, "Short"}}})
	s := New(theme.DefaultDark())
	s.Reset(string(raw))
	host := ui.NewHost(theme.DefaultDark(), s)
	host.Resize(80, 16)
	buf := surface.NewCellBuffer(80, 16)
	host.Paint(buf)

	for b.Loop() {
		host.MarkLayout()
		host.Paint(buf)
	}
}

// dragQuestionText drags across one painted phrase and returns what the Host
// copied on release.
func dragQuestionText(t *testing.T, host *ui.Host, width, height int, text string) []string {
	t.Helper()
	var copied []string
	host.SetClipboardCopy(func(s string) tea.Cmd { copied = append(copied, s); return nil })
	x, y, ok := bufferFind(paintQuestion(host, width, height), text)
	if !ok {
		t.Fatalf("missing target %q", text)
	}
	end := x + len([]rune(text)) - 1
	host.Handle(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
	host.Handle(tea.MouseMotionMsg{X: end, Y: y, Button: tea.MouseLeft})
	paintQuestion(host, width, height)
	host.Handle(tea.MouseReleaseMsg{X: end, Y: y, Button: tea.MouseLeft})
	if len(copied) != 0 {
		t.Fatal("release copied question text")
	}
	host.Handle(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	return copied
}

func TestQuestionAndChoiceTextAreSelectableWithoutChoosing(t *testing.T) {
	const width, height = 64, 14
	screen, host := questionHost(t, []Item{{Question: "Which database should we use?", Options: []string{"PostgreSQL cluster", "SQLite file"}}}, width, height)
	host.SetPointerTextSelection(true)
	if got := dragQuestionText(t, host, width, height, "database should"); len(got) != 1 || got[0] != "database should" {
		t.Fatalf("question copy = %q", got)
	}
	if got := dragQuestionText(t, host, width, height, "PostgreSQL cluster"); len(got) != 1 || got[0] != "PostgreSQL cluster" {
		t.Fatalf("choice copy = %q", got)
	}
	if screen.Reviewing() || screen.Answer(0) != "" {
		t.Fatalf("selecting choice text chose it: reviewing=%v answer=%q", screen.Reviewing(), screen.Answer(0))
	}
	// A plain click still chooses on release.
	x, y, _ := bufferFind(paintQuestion(host, width, height), "SQLite file")
	if press := host.Handle(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft}); press.Action != nil || screen.Answer(0) != "" {
		t.Fatal("press chose before release")
	}
	host.Handle(tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseLeft})
	if screen.Answer(0) != "SQLite file" {
		t.Fatalf("click answer = %q, want SQLite file", screen.Answer(0))
	}
}
