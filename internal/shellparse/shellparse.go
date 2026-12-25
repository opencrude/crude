// Package shellparse reads bash command lines without a limit on what they
// contain, but with one on how deeply they nest.
package shellparse

import (
	"errors"
	"runtime"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// maxFrames is the most function calls that may be open while the parser
// reads. The parser calls itself for each nested $(…), and a long line of "$("
// overflowed the stack, which ends the program.
const maxFrames = 5000

// ErrTooDeep reports a line with more nested parts than Parse accepts.
var ErrTooDeep = errors.New("the command has too many nested parts")

// Parse returns the syntax tree of a bash command line.
func Parse(line string) (*syntax.File, error) {
	return syntax.NewParser(syntax.Variant(syntax.LangBash)).Parse(reader{strings.NewReader(line)}, "")
}

// reader stops a parser that is nested too deeply. The parser asks for the text
// in small pieces from its innermost call, so the depth is exact; a count of
// brackets would also count those in quotes and here-documents.
type reader struct{ text *strings.Reader }

func (r reader) Read(p []byte) (int, error) {
	var frame [1]uintptr
	if runtime.Callers(maxFrames, frame[:]) > 0 {
		return 0, ErrTooDeep
	}
	return r.text.Read(p)
}
