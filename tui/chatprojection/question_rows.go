package chatprojection

import (
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	toolargs "crude/agent/tools"
	"crude/tui/rendering"
	"crude/tui/ui"
	"crude/types/attachment"
	"crude/types/conversation"
)

// question_rows.go paints a settled question as the exchange it was, in the
// transcript's own vocabulary: the tool rail continues under the title as it
// does for every open tool body, each question is in quiet ink, and the
// person's answer branches from it with the activity tree's connector, in
// full ink, with its attachments as the chips a prompt shows. No color or
// border of its own. The rows derive from the canonical result text only when
// it is laid out; the text itself is never changed, so copy, search and the
// model's evidence stay exact.

// answerBranch joins an answer to its question; answerHang aligns the rows
// of a wrapped answer under its text.
const (
	answerBranch = "└─ "
	answerHang   = "   "
)

// questionAnswer is one question and its answer in a question result. The
// answer bounds are rune offsets into the result text, the coordinates of its
// attachment spans.
type questionAnswer struct {
	question               string
	answer                 string
	answerStart, answerEnd int
}

// parseQuestionAnswers reads the result the question tool returns for an
// answered request: "Q1: question\nA1: answer" pairs in order, separated by a
// blank line, where a pair without a question text is "A1: answer". Anything
// else, such as an answer supplied by another agent, is not a match and keeps
// the ordinary result rows.
func parseQuestionAnswers(content string) ([]questionAnswer, bool) {
	var pairs []questionAnswer
	pos := 0
	for index := 1; ; index++ {
		n := strconv.Itoa(index)
		var item questionAnswer
		var answerAt int
		switch {
		case strings.HasPrefix(content[pos:], "Q"+n+": "):
			start := pos + len("Q"+n+": ")
			end := strings.Index(content[start:], "\nA"+n+": ")
			if end < 0 {
				return nil, false
			}
			item.question = content[start : start+end]
			answerAt = start + end + len("\nA"+n+": ")
		case strings.HasPrefix(content[pos:], "A"+n+": "):
			answerAt = pos + len("A"+n+": ")
		default:
			return nil, false
		}
		next := strconv.Itoa(index + 1)
		end := len(content)
		for _, marker := range []string{"\n\nQ" + next + ": ", "\n\nA" + next + ": "} {
			if at := strings.Index(content[answerAt:], marker); at >= 0 && answerAt+at < end {
				end = answerAt + at
			}
		}
		item.answer = content[answerAt:end]
		item.answerStart = utf8.RuneCountInString(content[:answerAt])
		item.answerEnd = item.answerStart + utf8.RuneCountInString(item.answer)
		pairs = append(pairs, item)
		if end == len(content) {
			return pairs, true
		}
		pos = end + 2
	}
}

// A question or answer longer than these rows shows its first rows, ended by
// an ellipsis, until the person opens the row.
const (
	questionPreviewRows = 3
	answerPreviewRows   = 6
)

// appendQuestionAnswers paints the pairs of an answered question below its
// title, bounded by the preview rows when preview is set. It reports false
// when the result is not an answer list, so the caller keeps the ordinary
// rows.
func (ml *messageLines) appendQuestionAnswers(msg conversation.ChatMessage, width int, preview bool) bool {
	rows, _, ok := answeredQuestionRows(msg, width, preview)
	if ok {
		ml.lines = append(ml.lines, rows.lines...)
		ml.native = append(ml.native, rows.native...)
	}
	return ok
}

// answeredQuestionHasMore reports whether the preview of an answered question
// leaves out text, so its title offers to open it.
func answeredQuestionHasMore(msg conversation.ChatMessage, width int) bool {
	_, more, ok := answeredQuestionRows(msg, width, true)
	return !ok || more
}

// answeredQuestionRows lays out the pairs of an answered question: each
// question in quiet ink, then its answer behind the tree connector. With
// preview, a long block keeps its first rows and more reports the cut.
func answeredQuestionRows(msg conversation.ChatMessage, width int, preview bool) (ml messageLines, more, ok bool) {
	pairs, ok := parseQuestionAnswers(msg.Content)
	if !ok || width <= 0 {
		return ml, false, ok
	}
	body := max(1, width-rendering.VisibleWidth(structuredGutter(width)))
	block := func(rows []PaintLine, limit int) {
		if preview && len(rows) > limit {
			more = true
			// The ellipsis follows a whole row after a space, and a cut word
			// directly.
			last := TruncatePaintLine(rows[limit-1], max(0, body-2))
			ellipsis := " …"
			if last.VisibleWidth() < rows[limit-1].VisibleWidth() {
				ellipsis = "…"
			}
			last.Spans = append(slices.Clip(last.Spans), RowSpan{Text: ellipsis, Role: ui.ColorMuted})
			rows = append(rows[:limit-1:limit-1], last)
		}
		for _, row := range rows {
			ml.appendStructuredLine(row, width)
		}
	}
	for index, pair := range pairs {
		if index > 0 {
			ml.appendStructuredLine(PaintLine{}, width)
		}
		var question []PaintLine
		if text := strings.TrimSpace(pair.question); text != "" {
			for logical := range strings.SplitSeq(text, "\n") {
				line := PaintLine{Spans: []RowSpan{{Text: rendering.ExpandTabs(logical, 4), Role: ui.ColorMuted}}}
				question = append(question, wrapPaintLine(line, body)...)
			}
		}
		block(question, questionPreviewRows)
		lead := RowSpan{Text: answerBranch, Role: ui.ColorMuted}
		text := strings.TrimSpace(pair.answer)
		if text == toolargs.OpenAnswer {
			continue // the person's message below has the answer
		}
		if text == "" || text == "(no answer)" {
			ml.appendStructuredLine(PaintLine{Spans: []RowSpan{lead, {Text: "No answer", Role: ui.ColorMuted}}}, width)
			continue
		}
		source, markers := answerSource(msg, pair)
		offsets := make(map[rune]attachmentCopyOffset)
		available := max(1, body-rendering.VisibleWidth(answerBranch))
		var answer []PaintLine
		for logical := range strings.SplitSeq(source, "\n") {
			line := PaintLine{Spans: []RowSpan{{Text: rendering.ExpandTabs(logical, 4), Role: ui.ColorFg}}}
			for _, row := range wrapPaintLine(line, available) {
				row = restoreAttachmentSpans(row, msg.InternalID, markers, offsets)
				row.Spans = append([]RowSpan{lead}, row.Spans...)
				answer = append(answer, row)
				lead = RowSpan{Text: answerHang}
			}
		}
		block(answer, answerPreviewRows)
	}
	if more {
		ml.appendStructuredLine(PaintLine{Spans: []RowSpan{{Text: "Expand for full text", Role: ui.ColorMuted}}}, width)
	}
	return ml, more, true
}

// answerSource is the trimmed answer text with each attachment the result
// names replaced by one private marker rune per label rune, as prompts are,
// so a chip wraps as one word and restores to its exact target.
func answerSource(msg conversation.ChatMessage, pair questionAnswer) (string, map[rune]attachment.Target) {
	trimmed := strings.TrimSpace(pair.answer)
	if len(msg.Attachments) == 0 {
		return trimmed, nil
	}
	runes := []rune(trimmed)
	lead := utf8.RuneCountInString(pair.answer) - utf8.RuneCountInString(strings.TrimLeft(pair.answer, " \t\r\n"))
	markers := make(map[rune]attachment.Target)
	marker := rune(0xe000)
	for _, target := range msg.Attachments {
		if !target.Valid(msg.Content) || target.Start < pair.answerStart || target.End > pair.answerEnd {
			continue
		}
		start, end := target.Start-pair.answerStart-lead, target.End-pair.answerStart-lead
		if start < 0 || end > len(runes) {
			continue
		}
		for marker <= 0xf8ff && strings.ContainsRune(msg.Content, marker) {
			marker++
		}
		if marker > 0xf8ff {
			break
		}
		markers[marker] = target
		for i := start; i < end; i++ {
			runes[i] = marker
		}
		marker++
	}
	return string(runes), markers
}
