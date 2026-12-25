// Package emmet runs the pinned upstream Emmet bundle without exposing host
// APIs. Call Expand from an I/O worker, not a rendering or input goroutine.
package emmet

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"crude/text/snippet"
	"crude/types/insight"
)

const (
	maxLine         = 8 << 10
	maxWrap         = 8 << 10
	executionBudget = 150 * time.Millisecond
)

// ErrNoAbbreviation reports ordinary input without an abbreviation to expand.
var ErrNoAbbreviation = errors.New("no abbreviation at the caret")

// Request contains a detached line and byte offset. An explicit Abbreviation
// can wrap Selection instead. The caller admits the syntax and source context.
type Request struct {
	Type         string `json:"type"`
	Syntax       string `json:"syntax"`
	Line         string `json:"line"`
	Cursor       int    `json:"cursor"`
	Abbreviation string `json:"abbreviation,omitempty"`
	Selection    string `json:"selection,omitempty"`
	Indent       string `json:"indent"`
	BaseIndent   string `json:"baseIndent"`
	Newline      string `json:"newline"`
}

// Expansion replaces the exact byte range with Text and its existing snippet plan.
type Expansion struct {
	Start, End int
	Text       string
	Snippet    *insight.CompletionSnippet
}

// expanded is the answer of the pinned bundle, with offsets in UTF-16 units.
type expanded struct {
	Start  int    `json:"start"`
	End    int    `json:"end"`
	Text   string `json:"text"`
	Fields []struct {
		Index int    `json:"index"`
		Text  string `json:"text"`
	} `json:"fields"`
}

// Expand calls the upstream extraction, wrapping and expansion functions with
// a bounded, inert input. Successful results carry no runtime objects.
func (e *Engine) Expand(ctx context.Context, request Request) (Expansion, error) {
	if request.Type != "markup" && request.Type != "stylesheet" || len(request.Syntax) == 0 || len(request.Syntax) > 32 ||
		len(request.Line) > maxLine || len(request.Selection) > maxWrap || len(request.Abbreviation) > 1024 || len(request.Indent) > 16 ||
		strings.Trim(request.Indent, " \t") != "" || len(request.BaseIndent) > 256 || strings.Trim(request.BaseIndent, " \t") != "" || request.Newline != "\n" && request.Newline != "\r\n" ||
		strings.ContainsAny(request.Line, "\r\n\x00") || strings.ContainsRune(request.Selection, 0) || strings.ContainsRune(request.Abbreviation, 0) ||
		!utf8.ValidString(request.Line) || !utf8.ValidString(request.Selection) || !utf8.ValidString(request.Abbreviation) ||
		request.Cursor < 0 || request.Cursor > len(request.Line) || request.Cursor < len(request.Line) && !utf8.RuneStart(request.Line[request.Cursor]) {
		return Expansion{}, errors.New("invalid abbreviation input")
	}
	line := request.Line
	request.Cursor = codeUnits(line[:request.Cursor])
	out, err := e.run(ctx, request)
	if err != nil {
		return Expansion{}, err
	}
	start, end := byteIndex(line, out.Start), byteIndex(line, out.End)
	if start < 0 || end < start {
		return Expansion{}, errors.New("abbreviation returned an invalid source range")
	}
	if out.Text == "" {
		return Expansion{}, ErrNoAbbreviation
	}
	var encoded strings.Builder
	remaining := out.Text
	for i, field := range out.Fields {
		tag := "\x00" + strconv.Itoa(i) + "\x00"
		literal, tail, ok := strings.Cut(remaining, tag)
		if !ok || strings.ContainsRune(literal, 0) || strings.ContainsRune(field.Text, 0) || field.Index < 0 || field.Index > snippet.MaxStop {
			return Expansion{}, errors.New("abbreviation returned an invalid editable field")
		}
		encoded.WriteString(escape(literal))
		fmt.Fprintf(&encoded, "${%d:%s}", field.Index, escape(field.Text))
		remaining = tail
	}
	if strings.ContainsRune(remaining, 0) {
		return Expansion{}, errors.New("abbreviation returned an invalid field marker")
	}
	encoded.WriteString(escape(remaining))
	text, plan, err := snippet.Parse(encoded.String())
	if err != nil {
		return Expansion{}, err
	}
	return Expansion{Start: start, End: end, Text: text, Snippet: plan}, nil
}

var literalEscapes = strings.NewReplacer(`\`, `\\`, `$`, `\$`, `}`, `\}`)

func escape(s string) string { return literalEscapes.Replace(s) }

func codeUnits(s string) int {
	count := 0
	for _, r := range s {
		count++
		if r > 0xffff {
			count++
		}
	}
	return count
}

func byteIndex(s string, units int) int {
	for i, r := range s {
		if units == 0 {
			return i
		}
		units--
		if r > 0xffff {
			units--
		}
		if units < 0 {
			return -1
		}
	}
	if units == 0 {
		return len(s)
	}
	return -1
}
