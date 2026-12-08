package lspclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"crude/types/insight"

	"github.com/charmbracelet/x/powernap/pkg/lsp/protocol"
)

// maxHoverBytes bounds one hover answer. Symbol documentation is short; a
// larger answer is a broken or hostile server, not text to lay out.
const maxHoverBytes = 128 << 10

var errHoverResult = errors.New("invalid or oversized language-server hover")

// RequestHover returns the symbol documentation at (line, col), a UTF-16 wire
// position. Markdown is kept as Markdown: the shell renders it.
func (l *LSPIntegration) RequestHover(ctx context.Context, filePath string, line, col int) (insight.LSPHover, error) {
	defer l.observeRequest("hover", time.Now())
	l.mu.Lock()
	fp := filepath.Clean(filePath)
	state, ok := l.openFiles[fp]
	if l.client == nil || !ok {
		l.mu.Unlock()
		return insight.LSPHover{}, fmt.Errorf("file not open in LSP")
	}
	uri := state.uri
	client := l.client
	version := stateVersion(state)
	l.mu.Unlock()

	raw, err := client.RequestHover(ctx, uri, protocol.Position{Line: uint32(line), Character: uint32(col)})
	if !l.currentDocument(fp, client, state, version) {
		return insight.LSPHover{}, context.Canceled
	}
	if err != nil {
		return insight.LSPHover{}, err
	}
	return parseHover(raw)
}

// parseHover accepts every shape LSP 3.17 allows for Hover.contents:
// MarkupContent, a MarkedString (a Markdown string or a {language, value}
// code block) and an array of MarkedStrings.
func parseHover(raw json.RawMessage) (insight.LSPHover, error) {
	if len(raw) > maxHoverBytes || !utf8.Valid(raw) {
		return insight.LSPHover{}, errHoverResult
	}
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return insight.LSPHover{}, nil
	}
	var input struct {
		Contents json.RawMessage `json:"contents"`
		Range    *struct {
			Start, End struct{ Line, Character uint32 }
		} `json:"range"`
	}
	if json.Unmarshal(raw, &input) != nil {
		return insight.LSPHover{}, errHoverResult
	}
	text, markdown, err := hoverContents(input.Contents)
	if err != nil {
		return insight.LSPHover{}, err
	}
	out := insight.LSPHover{Text: strings.TrimSpace(text), Markdown: markdown}
	if out.Text == "" {
		return insight.LSPHover{}, nil
	}
	if r := input.Range; r != nil {
		start := insight.LSPNavigationPosition{Line: int(r.Start.Line), Character: int(r.Start.Character)}
		end := insight.LSPNavigationPosition{Line: int(r.End.Line), Character: int(r.End.Character)}
		if start.Line < end.Line || start.Line == end.Line && start.Character < end.Character {
			out.Range = &insight.LSPNavigationRange{Start: start, End: end}
		}
	}
	return out, nil
}

func hoverContents(raw json.RawMessage) (string, bool, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return "", false, nil
	}
	if raw[0] == '[' {
		var parts []json.RawMessage
		if json.Unmarshal(raw, &parts) != nil {
			return "", false, errHoverResult
		}
		texts := make([]string, 0, len(parts))
		for _, part := range parts {
			text, err := markedString(part)
			if err != nil {
				return "", false, err
			}
			if strings.TrimSpace(text) != "" {
				texts = append(texts, strings.TrimSpace(text))
			}
		}
		return strings.Join(texts, "\n\n"), true, nil
	}
	var markup struct {
		Kind     *string `json:"kind"`
		Value    string  `json:"value"`
		Language *string `json:"language"`
	}
	if raw[0] == '{' {
		if json.Unmarshal(raw, &markup) != nil {
			return "", false, errHoverResult
		}
		if markup.Kind != nil {
			switch *markup.Kind {
			case "markdown":
				return markup.Value, true, nil
			case "plaintext":
				return markup.Value, false, nil
			}
			return "", false, errHoverResult
		}
	}
	text, err := markedString(raw)
	return text, true, err
}

// markedString returns a MarkedString as Markdown. A {language, value} pair is
// a fenced code block whose fence is longer than any backtick run inside it.
func markedString(raw json.RawMessage) (string, error) {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text, nil
	}
	var code struct {
		Language *string `json:"language"`
		Value    *string `json:"value"`
	}
	if json.Unmarshal(raw, &code) != nil || code.Language == nil || code.Value == nil {
		return "", errHoverResult
	}
	fence := "```"
	for strings.Contains(*code.Value, fence) {
		fence += "`"
	}
	language := strings.Map(func(r rune) rune {
		if r == '`' || r == '\n' || r == '\r' {
			return -1
		}
		return r
	}, *code.Language)
	return fence + language + "\n" + strings.Trim(*code.Value, "\n") + "\n" + fence, nil
}
