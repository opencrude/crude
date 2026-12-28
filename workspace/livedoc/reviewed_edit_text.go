package livedoc

import (
	"errors"
	"strconv"
	"strings"
	"unicode"

	"github.com/bluekeyes/go-gitdiff/gitdiff"

	"crude/text/textdiff"
)

// appendReviewedDiff writes the change of one file as a Git patch without
// context, from the shared exact-byte line diff. CR and other control
// characters stay visible, including mixed line-ending changes; presentation
// never normalizes bytes that the immutable plan will change.
func appendReviewedDiff(path, before, after string, created bool, appendText func(string) error) error {
	hunks := textdiff.Hunks(before, after)
	if len(hunks) == 0 && !created {
		return errors.New("the change has no reviewable lines")
	}
	file := gitdiff.File{OldName: path, NewName: path}
	if created {
		file = gitdiff.File{NewName: path, IsNew: true, NewMode: 0o100644}
	}
	for _, hunk := range hunks {
		fragment := &gitdiff.TextFragment{
			OldPosition: reviewPosition(hunk.OldStart, hunk.OldLines), OldLines: int64(len(hunk.OldLines)), LinesDeleted: int64(len(hunk.OldLines)),
			NewPosition: reviewPosition(hunk.NewStart, hunk.NewLines), NewLines: int64(len(hunk.NewLines)), LinesAdded: int64(len(hunk.NewLines)),
		}
		for _, side := range []struct {
			op    gitdiff.LineOp
			lines []string
		}{{gitdiff.OpDelete, hunk.OldLines}, {gitdiff.OpAdd, hunk.NewLines}} {
			for _, line := range side.lines {
				if len(line) > reviewedEditTextBytes {
					return errors.New("this change is too large to review here; make the change in smaller steps")
				}
				text, ended := strings.CutSuffix(line, "\n")
				if text = reviewLine(text); ended {
					text += "\n"
				}
				fragment.Lines = append(fragment.Lines, gitdiff.Line{Op: side.op, Line: text})
			}
		}
		file.TextFragments = append(file.TextFragments, fragment)
	}
	return appendText(file.String())
}

// reviewPosition is the one-based first line of one side of a hunk. A side with
// no lines names the line before it.
func reviewPosition(start int, lines []string) int64 {
	if len(lines) > 0 {
		start++
	}
	return int64(start)
}

func reviewControl(r rune) bool {
	return unicode.IsControl(r) || r == '\u2028' || r == '\u2029' ||
		r >= '\u202a' && r <= '\u202e' || r >= '\u2066' && r <= '\u2069'
}

func reviewLine(line string) string {
	var out strings.Builder
	for _, r := range line {
		if r != '\t' && reviewControl(r) {
			escaped := strconv.QuoteRune(r)
			out.WriteString(escaped[1 : len(escaped)-1])
		} else {
			out.WriteRune(r)
		}
	}
	return out.String()
}
