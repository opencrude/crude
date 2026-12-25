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

// Argv returns the arguments of a line that runs one program with plain
// arguments: no variable, no redirect, no second command. A path of Windows
// that stands without quotes keeps its backslashes.
func Argv(line string) ([]string, bool) {
	file, err := Parse(line)
	if err != nil || len(file.Stmts) != 1 {
		return nil, false
	}
	statement := file.Stmts[0]
	call, ok := statement.Cmd.(*syntax.CallExpr)
	if !ok || len(call.Assigns) > 0 || len(statement.Redirs) > 0 || statement.Background || statement.Negated {
		return nil, false
	}
	argv := make([]string, len(call.Args))
	for i, word := range call.Args {
		for _, part := range word.Parts {
			text, ok := plainText(part, i == 0)
			if !ok {
				return nil, false
			}
			argv[i] += text
		}
	}
	return argv, len(argv) > 0
}

func plainText(part syntax.WordPart, program bool) (string, bool) {
	switch part := part.(type) {
	case *syntax.Lit:
		if program {
			return part.Value, true
		}
		return unescape(part.Value, ""), true
	case *syntax.SglQuoted:
		return part.Value, !part.Dollar
	case *syntax.DblQuoted:
		var text strings.Builder
		for _, inner := range part.Parts {
			literal, ok := inner.(*syntax.Lit)
			if !ok {
				return "", false
			}
			text.WriteString(unescape(literal.Value, "\\\"$`"))
		}
		return text.String(), !part.Dollar
	}
	return "", false
}

// unescape removes the backslash before each character of only, or before any
// character when only is empty.
func unescape(text, only string) string {
	var out strings.Builder
	for i := 0; i < len(text); i++ {
		if text[i] == '\\' && i+1 < len(text) && (only == "" || strings.IndexByte(only, text[i+1]) >= 0) {
			i++
		}
		out.WriteByte(text[i])
	}
	return out.String()
}
