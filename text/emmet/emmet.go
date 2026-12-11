// Package emmet runs the pinned upstream Emmet bundle without exposing host
// APIs. Call Expand from an I/O worker, not a rendering or input goroutine.
package emmet

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"crude/text/snippet"
	"crude/types/insight"
	"github.com/dop251/goja"
)

//go:embed bundle.js
var bundle string

//go:embed bundle.json
var manifest []byte

//go:embed stylesheet_index.json
var stylesheetIndex string

const (
	maxLine         = 8 << 10
	maxWrap         = 8 << 10
	executionBudget = 150 * time.Millisecond
	idleRetention   = 45 * time.Second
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

var compiled = sync.OnceValues(func() (*goja.Program, error) {
	if err := VerifyBundle(); err != nil {
		return nil, err
	}
	return goja.Compile("pinned-emmet.js", bundle, true)
})

// VerifyBundle checks the generated asset against its pinned content digest.
func VerifyBundle() error {
	var inventory struct {
		SHA           string `json:"sha256"`
		StylesheetSHA string `json:"stylesheetSHA256"`
	}
	if err := json.Unmarshal(manifest, &inventory); err != nil {
		return err
	}
	digest := sha256.Sum256([]byte(bundle))
	if hex.EncodeToString(digest[:]) != inventory.SHA {
		return errors.New("embedded abbreviation bundle does not match its inventory")
	}
	digest = sha256.Sum256([]byte(stylesheetIndex))
	if hex.EncodeToString(digest[:]) != inventory.StylesheetSHA {
		return errors.New("embedded stylesheet index does not match its inventory")
	}
	return nil
}

// Engine serializes all access to a private, lazy JavaScript runtime. Its zero
// value can expand requests. Close releases runtime and cached data immediately.
type Engine struct {
	mu         sync.Mutex
	vm         *goja.Runtime
	timer      *time.Timer
	generation uint64
}

// Close discards the current runtime and its timer. A later call can initialize another.
func (e *Engine) Close() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.generation++
	if e.timer != nil {
		e.timer.Stop()
		e.timer = nil
	}
	e.vm = nil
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
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return Expansion{}, err
	}
	initialize := e.vm == nil
	var program *goja.Program
	if initialize {
		// Compiling the fixed asset is not an interruptible JS execution.
		// Do not charge process-wide compilation to the first abbreviation.
		var err error
		program, err = compiled()
		if err != nil {
			return Expansion{}, err
		}
		if err := ctx.Err(); err != nil {
			return Expansion{}, err
		}
	}
	ctx, cancel := context.WithTimeout(ctx, executionBudget)
	defer cancel()
	if e.timer != nil {
		e.timer.Stop()
	}
	e.generation++
	generation := e.generation
	defer func() {
		if e.vm != nil {
			e.timer = time.AfterFunc(idleRetention, func() {
				e.mu.Lock()
				defer e.mu.Unlock()
				if e.generation == generation {
					e.vm = nil
					e.timer = nil
				}
			})
		}
	}()
	if initialize {
		e.vm = goja.New()
		e.vm.SetFieldNameMapper(goja.TagFieldNameMapper("json", true))
	}
	vm := e.vm
	interrupted := make(chan struct{})
	stop := context.AfterFunc(ctx, func() { vm.Interrupt(ctx.Err()); close(interrupted) })
	defer func() {
		if !stop() {
			<-interrupted
			vm.ClearInterrupt()
			e.vm = nil
		}
	}()
	if initialize {
		if _, err := vm.RunProgram(program); err != nil {
			e.vm = nil
			return Expansion{}, err
		}
	}
	callable, ok := goja.AssertFunction(vm.Get("CrudeEmmet").ToObject(vm).Get("expand"))
	if !ok {
		return Expansion{}, errors.New("embedded abbreviation adapter is unavailable")
	}
	// Only primitives are admitted. No Go methods or host objects are exposed.
	args := map[string]any{"type": request.Type, "syntax": request.Syntax, "line": line, "cursor": request.Cursor,
		"abbreviation": request.Abbreviation, "selection": request.Selection, "indent": request.Indent, "newline": request.Newline, "baseIndent": request.BaseIndent}
	if request.Type == "stylesheet" {
		args["stylesheetIndex"] = stylesheetIndex
	}
	value, err := callable(goja.Undefined(), vm.ToValue(args))
	if err != nil {
		return Expansion{}, err
	}
	if goja.IsNull(value) {
		return Expansion{}, ErrNoAbbreviation
	}
	var out struct {
		Start  int    `json:"start"`
		End    int    `json:"end"`
		Text   string `json:"text"`
		Fields []struct {
			Index int    `json:"index"`
			Text  string `json:"text"`
		} `json:"fields"`
	}
	if err := vm.ExportTo(value, &out); err != nil {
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
