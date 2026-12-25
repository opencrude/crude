//go:build !js

package emmet

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/dop251/goja"
)

const idleRetention = 45 * time.Second

//go:embed bundle.js
var bundle string

//go:embed bundle.json
var manifest []byte

//go:embed stylesheet_index.json
var stylesheetIndex string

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

// run expands one checked request. Its cursor counts UTF-16 units.
func (e *Engine) run(ctx context.Context, request Request) (expanded, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return expanded{}, err
	}
	initialize := e.vm == nil
	var program *goja.Program
	if initialize {
		// Compiling the fixed asset is not an interruptible JS execution.
		// Do not charge process-wide compilation to the first abbreviation.
		var err error
		program, err = compiled()
		if err != nil {
			return expanded{}, err
		}
		if err := ctx.Err(); err != nil {
			return expanded{}, err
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
			return expanded{}, err
		}
	}
	callable, ok := goja.AssertFunction(vm.Get("CrudeEmmet").ToObject(vm).Get("expand"))
	if !ok {
		return expanded{}, errors.New("embedded abbreviation adapter is unavailable")
	}
	// Only primitives are admitted. No Go methods or host objects are exposed.
	args := map[string]any{"type": request.Type, "syntax": request.Syntax, "line": request.Line, "cursor": request.Cursor,
		"abbreviation": request.Abbreviation, "selection": request.Selection, "indent": request.Indent, "newline": request.Newline, "baseIndent": request.BaseIndent}
	if request.Type == "stylesheet" {
		args["stylesheetIndex"] = stylesheetIndex
	}
	value, err := callable(goja.Undefined(), vm.ToValue(args))
	if err != nil {
		return expanded{}, err
	}
	if goja.IsNull(value) {
		return expanded{}, ErrNoAbbreviation
	}
	var out expanded
	if err := vm.ExportTo(value, &out); err != nil {
		return expanded{}, err
	}
	return out, nil
}

// BrowserFiles returns the pinned bundle and its stylesheet index for the
// page that serves a browser shell.
func BrowserFiles() (script, stylesheets string) { return bundle, stylesheetIndex }
