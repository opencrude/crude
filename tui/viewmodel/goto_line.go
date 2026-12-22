package viewmodel

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"crude/tui/editor"
	"crude/tui/ui"
)

// openGoToLine asks for a line in the active file. It uses the shared text
// dialog, pre-filled with the cursor's line and selected, so typing a number
// replaces it. Enter jumps; Esc leaves the cursor where it was.
func (m *App) openGoToLine() {
	if large := m.activeLargeView(); large != nil {
		hint := "Line, line:column or percent (50%)"
		if n, ok := large.Doc().Lines(); ok {
			hint = fmt.Sprintf("Line 1-%d, line:column or 50%%", n)
		}
		m.openTextPrompt(ui.TextPromptGoToLine, "Go to line", hint, "", func(value string) error {
			if m.activeLargeView() != large {
				return errors.New("select the file again")
			}
			value = strings.TrimSpace(value)
			if raw, ok := strings.CutSuffix(value, "%"); ok {
				percent, err := strconv.Atoi(raw)
				if err != nil || percent < 0 || percent > 100 {
					return errors.New("enter a percentage from 0% to 100%")
				}
				m.recordNavigationOrigin()
				large.GoToPercent(percent)
				return nil
			}
			lines, _ := large.Doc().Lines()
			line, col, err := parseLinePosition(value, lines)
			if err != nil {
				return err
			}
			m.recordNavigationOrigin()
			return large.GoToLine(line, col)
		})
		return
	}
	ed := m.EditorState.Editor
	if ed == nil || !ed.IsOpen() {
		return
	}
	st := m.openTextPrompt(ui.TextPromptGoToLine, "Go to line",
		fmt.Sprintf("Line 1-%d, or line:column", max(1, ed.LineCount())),
		strconv.Itoa(ed.CursorLine()+1), m.jumpToLine)
	if st != nil {
		st.Edit.SelectAll()
	}
}

// jumpToLine moves the cursor to a 1-based line, or to a line and column, and
// marks that line as a landing cue: clearly visible, but not a selection, so
// typing does not replace the line. A target that is already on screen does
// not move the view; a target further away lands with context around it.
func (m *App) jumpToLine(value string) error {
	ed := m.EditorState.Editor
	if ed == nil || !ed.IsOpen() {
		return errors.New("open a file to go to a line")
	}
	lines := max(1, ed.LineCount())
	line, column, err := parseLinePosition(value, int64(lines))
	if err != nil {
		return err
	}
	index := int(line)
	// SetCursorPosition clamps the column to the line, so a column past the
	// end of a short line lands at its end.
	ed.SetCursorPosition(index, int(column))
	ed.SetLandingRange(index, 0, editor.LineVisualWidth(ed.LineText(index), ed.TabWidth()))
	ed.ScrollToCursor()
	return nil
}

func parseLinePosition(value string, lines int64) (int64, int64, error) {
	lineText, columnText, hasColumn := strings.Cut(strings.TrimSpace(value), ":")
	line, err := strconv.ParseInt(strings.TrimSpace(lineText), 10, 64)
	if err != nil || lines == 0 && line < 1 {
		return 0, 0, errors.New("enter a line number, for example 42")
	}
	if line < 1 || lines > 0 && line > lines {
		return 0, 0, fmt.Errorf("this file has %d lines. Enter 1-%d", lines, lines)
	}
	column := 1
	if hasColumn {
		column, err = strconv.Atoi(strings.TrimSpace(columnText))
		if err != nil || column < 1 {
			return 0, 0, errors.New("enter the column after the colon, for example 42:5")
		}
	}
	return line - 1, int64(column - 1), nil
}
