package langserver

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"unicode/utf16"

	"crude/lsp/lspedit"
	"crude/lsp/lspsemantic"
	"crude/types/insight"
	"crude/workspace/document"
)

// SemanticTokenClient is optional: unsupported transports never need a dummy
// implementation and do not cause a second language-server process.
type SemanticTokenClient interface {
	RequestSemanticTokens(context.Context, string, string, string, insight.LSPSemanticRange) (insight.LSPSemanticResponse, error)
}

// SemanticBase is the previous semantic result that a delta request builds on.
// Its producer and legend must still match before a delta is applied.
type SemanticBase struct {
	boundary insight.Boundary
	result   lspsemantic.Result
	support  insight.LSPSemanticSupport
}

// Bytes is the memory that the retained base holds for its token data.
func (b *SemanticBase) Bytes() int {
	if b == nil {
		return 0
	}
	return len(b.result.Data) * 4
}

// SemanticColorsFence returns the check that semantic colors still describe
// the synchronized source, provider and context.
func (m *Manager) SemanticColorsFence(boundary insight.Boundary, wire int) (func() error, error) {
	return m.semanticFence(boundary, wire, formattingGate, "semantic colors")
}

// SemanticTokens requests semantic colors for one range, as a delta against
// base when the server and legend allow it.
func (m *Manager) SemanticTokens(ctx context.Context, source insight.Source, span insight.LSPSemanticRange, text string, base *SemanticBase) (insight.LSPSemanticSet, *SemanticBase, error) {
	if !m.featureOn(formattingGate) {
		return insight.LSPSemanticSet{}, nil, errors.New("semantic colors need enabled Code Intelligence")
	}
	var result insight.LSPSemanticSet
	var next *SemanticBase
	err := m.trackInflight(func() error {
		if err := m.awaitSynchronized(ctx, source.Path); err != nil {
			return err
		}
		client, request, valid, stop := m.requestClientWithin(ctx, source.Path, ManualRequestTimeout)
		defer stop()
		if client == nil {
			return errors.New("semantic colors need a synchronized language server")
		}
		m.mu.Lock()
		doc := m.documents[filepath.Clean(source.Path)]
		wire := 0
		var boundary insight.Boundary
		if doc != nil && doc.opened && !doc.syncPending {
			wire, boundary = doc.wireVersion, doc.boundary
			boundary.Context.UnknownInputs = slices.Clone(boundary.Context.UnknownInputs)
		}
		m.mu.Unlock()
		if boundary.Source != source {
			return document.ErrRevision
		}
		fence, err := m.semanticFence(boundary, wire, formattingGate, "semantic colors")
		if err != nil {
			return err
		}
		result = insight.LSPSemanticSet{Boundary: boundary, WireVersion: wire, Range: span}
		provider, ok := client.(SemanticTokenClient)
		if !ok {
			result.Unsupported = true
			return fence()
		}
		support, err := provider.RequestSemanticTokens(request, source.Path, "support", "", span)
		if err != nil {
			return err
		}
		if !valid() || request.Err() != nil {
			return context.Canceled
		}
		if err := fence(); err != nil {
			return err
		}
		if support.WireVersion != wire {
			return document.ErrRevision
		}
		if support.Unsupported {
			result.Unsupported = true
			return nil
		}
		legend := lspsemantic.Legend{Types: support.Support.Types, Modifiers: support.Support.Modifiers}
		if err := legend.Validate(); err != nil {
			return err
		}
		result.Types = slices.Clone(legend.Types)
		result.Modifiers = slices.Clone(legend.Modifiers)
		mode := "range"
		previous := ""
		if support.Support.Full {
			mode = "full"
			result.Full = true
			// A delta is specifically relative to a prior result, often from a
			// previous source/context generation. The producer and legend
			// must still be identical; the new answer is fenced and decoded
			// against the current source before any color can be installed.
			if support.Support.Delta && base != nil && base.result.ID != "" && base.boundary.Producer == boundary.Producer && base.boundary.Context.ID == boundary.Context.ID && reflect.DeepEqual(base.support, support.Support) {
				mode = "full/delta"
				previous = base.result.ID
			}
		} else if !support.Support.Range {
			result.Unsupported = true
			return nil
		}
		wireSpan := span
		if mode == "range" && wireSpan.End.Character == -1 {
			start, err := lspedit.Offset(text, wireSpan.End.Line, 0)
			if err != nil {
				return err
			}
			line := text[start:]
			if n := strings.IndexByte(line, '\n'); n >= 0 {
				line = line[:n]
				line = strings.TrimSuffix(line, "\r")
			}
			wireSpan.End.Character = 0
			for _, r := range line {
				wireSpan.End.Character += utf16.RuneLen(r)
			}
		}
		rangeStart, rangeEnd := 0, len(text)
		if mode == "range" {
			a, err := lspedit.Offset(text, wireSpan.Start.Line, wireSpan.Start.Character)
			if err != nil {
				return err
			}
			b, err := lspedit.Offset(text, wireSpan.End.Line, wireSpan.End.Character)
			if err != nil || b < a {
				return errors.New("invalid semantic source range")
			}
			rangeStart, rangeEnd = a, b
		}
		call := func(method, id string) (lspsemantic.Result, []lspsemantic.Span, error) {
			response, err := provider.RequestSemanticTokens(request, source.Path, method, id, wireSpan)
			if request.Err() != nil {
				return lspsemantic.Result{}, nil, request.Err()
			}
			if !valid() {
				return lspsemantic.Result{}, nil, context.Canceled
			}
			if err != nil {
				return lspsemantic.Result{}, nil, err
			}
			if err := fence(); err != nil {
				return lspsemantic.Result{}, nil, err
			}
			if response.WireVersion != wire || response.Unsupported || !reflect.DeepEqual(response.Support, support.Support) {
				return lspsemantic.Result{}, nil, document.ErrRevision
			}
			var raw lspsemantic.Result
			if method == "full/delta" {
				raw, err = lspsemantic.ParseDelta(response.JSON, base.result.Data)
			} else {
				raw, err = lspsemantic.ParseFull(response.JSON)
			}
			if err != nil {
				return lspsemantic.Result{}, nil, err
			}
			if raw.Null {
				return raw, nil, nil
			}
			spans, err := lspsemantic.DecodeContext(request, text, legend, raw.Data)
			if err == nil && method == "range" {
				for _, token := range spans {
					if token.End <= rangeStart || token.Start >= rangeEnd {
						return lspsemantic.Result{}, nil, errors.New("semantic token is outside the requested range")
					}
				}
			}
			return raw, spans, err
		}
		raw, spans, err := call(mode, previous)
		if err != nil && mode == "full/delta" && request.Err() == nil && valid() && fence() == nil {
			raw, spans, err = call("full", "")
		}
		if err != nil {
			return err
		}
		result.Null = raw.Null
		indices := make(map[string]int, len(legend.Types))
		for i, name := range legend.Types {
			indices[name] = i
		}
		result.Spans = make([]insight.LSPSemanticSpan, len(spans))
		for i, s := range spans {
			result.Spans[i] = insight.LSPSemanticSpan{Start: s.Start, End: s.End, Type: indices[s.Type], Modifiers: s.Modifiers}
		}
		if result.Full && !raw.Null && raw.ID != "" {
			next = &SemanticBase{boundary: boundary, result: raw, support: support.Support}
		}
		return fence()
	})
	if err != nil {
		return insight.LSPSemanticSet{}, nil, err
	}
	return result, next, ctx.Err()
}
