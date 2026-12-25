package emmet

import (
	"context"
	"encoding/json"
	"time"

	"crude/internal/webhelper"
)

// loadBudget covers the first load of the bundle over a slow connection.
const loadBudget = 20 * time.Second

// Engine runs the pinned bundle in a helper worker of the browser. Its zero
// value can expand requests.
type Engine struct{ helper webhelper.Helper }

// Close ends the worker. A later call can start another.
func (e *Engine) Close() { e.helper.Stop() }

func (e *Engine) run(ctx context.Context, request Request) (expanded, error) {
	load, cancel := context.WithTimeout(ctx, loadBudget)
	defer cancel()
	if _, err := e.helper.Call(load, "emmetReady", request.Type); err != nil {
		return expanded{}, err
	}
	ctx, stop := context.WithTimeout(ctx, executionBudget)
	defer stop()
	value, err := e.helper.Call(ctx, "emmet", map[string]any{"type": request.Type, "syntax": request.Syntax, "line": request.Line, "cursor": request.Cursor,
		"abbreviation": request.Abbreviation, "selection": request.Selection, "indent": request.Indent, "newline": request.Newline, "baseIndent": request.BaseIndent})
	if err != nil {
		return expanded{}, err
	}
	answer := value.String()
	if answer == "" {
		return expanded{}, ErrNoAbbreviation
	}
	var out expanded
	err = json.Unmarshal([]byte(answer), &out)
	return out, err
}
