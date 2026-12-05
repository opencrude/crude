package langserver

import (
	"cmp"
	"context"
	"errors"
	"path/filepath"
	"slices"

	"crude/lsp/lspedit"
	"crude/types/insight"
	"crude/types/setting"
	"crude/workspace/document"
)

// RangeFormatter is the optional range-formatting capability of a transport
// client. It is protocol support, not a second formatter or process owner.
type RangeFormatter interface {
	RequestRangeFormatting(context.Context, string, insight.LSPFormattingSpan, insight.LSPFormattingOptions) (insight.LSPFormattingResponse, error)
}

func formattingGate(s setting.LSP) bool { return s.Enabled }

// FormattingFence returns the check that a formatting answer still describes
// the synchronized source, provider and context.
func (m *Manager) FormattingFence(boundary insight.Boundary, wire int) (func() error, error) {
	return m.semanticFence(boundary, wire, formattingGate, "selection formatting")
}

// SelectionFormatting formats the selected ranges through the language server
// that serves the source. The answer is qualified by the exact source it saw.
func (m *Manager) SelectionFormatting(ctx context.Context, in insight.LSPFormattingRequest) (insight.LSPFormattingResult, error) {
	ctx, cancel := context.WithTimeout(ctx, ManualRequestTimeout)
	defer cancel()
	var out insight.LSPFormattingResult
	if !m.featureOn(formattingGate) {
		return out, errors.New("selection formatting needs enabled Code Intelligence")
	}
	err := m.trackInflight(func() error {
		if err := m.awaitSynchronized(ctx, in.Source.Path); err != nil {
			return err
		}
		client, request, valid, stop := m.requestClientWithin(ctx, in.Source.Path, ManualRequestTimeout)
		defer stop()
		if client == nil {
			return errors.New("selection formatting needs a synchronized language server")
		}
		m.mu.Lock()
		doc := m.documents[filepath.Clean(in.Source.Path)]
		text := ""
		wire := 0
		var boundary insight.Boundary
		if doc != nil && doc.opened && !doc.syncPending {
			wire, text, boundary = doc.wireVersion, doc.text, doc.boundary
			boundary.Context.UnknownInputs = slices.Clone(boundary.Context.UnknownInputs)
		}
		m.mu.Unlock()
		if boundary.Source != in.Source {
			return document.ErrRevision
		}
		fence, err := m.semanticFence(boundary, wire, formattingGate, "selection formatting")
		if err != nil {
			return err
		}
		if err = validateFormattingRanges(text, in); err != nil {
			return err
		}
		out = insight.LSPFormattingResult{Boundary: boundary, WireVersion: wire}
		formatter, supported := client.(RangeFormatter)
		if !supported {
			out.Unsupported = true
			return fence()
		}
		var edits []document.Edit
		replacementBytes := 0
		for _, span := range in.Ranges {
			response, err := formatter.RequestRangeFormatting(request, in.Source.Path, span, in.Options)
			if request.Err() != nil {
				return request.Err()
			}
			if !valid() {
				return context.Canceled
			}
			if err != nil {
				return err
			}
			if err = fence(); err != nil {
				return err
			}
			if response.WireVersion != wire {
				return document.ErrRevision
			}
			if response.Unsupported {
				out.Unsupported = true
				return nil
			}
			wireEdits, err := lspedit.ParseTextEdits(response.JSON)
			if err != nil {
				return err
			}
			for _, edit := range wireEdits {
				a, err := lspedit.Offset(text, edit.Line, edit.Col)
				if err != nil {
					return err
				}
				b, err := lspedit.Offset(text, edit.EndLine, edit.EndCol)
				if err != nil {
					return err
				}
				if a < span.Start || b > span.End || a > b {
					return errors.New("the formatter changed text outside the selection; select a complete block and try again")
				}
				replacementBytes += len(edit.NewText)
				if replacementBytes > document.MaxBytes {
					return document.ErrLimit
				}
				edits = append(edits, document.Edit{Start: a, End: b, Text: edit.NewText})
				if len(edits) > document.MaxEdits {
					return document.ErrLimit
				}
			}
		}
		if len(edits) == 0 {
			return fence()
		}
		slices.SortFunc(edits, func(a, b document.Edit) int {
			if c := cmp.Compare(a.Start, b.Start); c != 0 {
				return c
			}
			return cmp.Compare(a.End, b.End)
		})
		if _, _, err := document.Apply([]byte(text), edits); err != nil {
			return err
		}
		out.Edits = edits
		return fence()
	})
	if err != nil {
		return insight.LSPFormattingResult{}, err
	}
	return out, ctx.Err()
}
func validateFormattingRanges(text string, in insight.LSPFormattingRequest) error {
	if len(in.Ranges) == 0 || len(in.Ranges) > 256 || in.Options.TabSize < 1 || in.Options.TabSize > 32 {
		return errors.New("select text and use a valid indentation width")
	}
	last := -1
	for _, span := range in.Ranges {
		if span.Start < last || span.End <= span.Start {
			return errors.New("formatting selections overlap or are empty")
		}
		if _, _, err := lspedit.Position(text, span.Start); err != nil {
			return err
		}
		if _, _, err := lspedit.Position(text, span.End); err != nil {
			return err
		}
		last = span.End
	}
	return nil
}
