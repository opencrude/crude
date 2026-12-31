package core

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"unicode/utf8"

	"crude/core/coreprotocol"
	"crude/core/internal/rpccall"
	"crude/internal/terminalvt"
	"crude/types/control"
	"crude/types/inspect"
	"crude/types/usertext"
	"crude/workspace"
	"crude/workspace/document"
	"crude/workspace/terminalruntime"
)

// prepareControlDomain is called on the actor AFTER the gateway has resolved
// and authorized the actual descriptor. owner is trusted gateway attribution;
// it is never derived from request input or a claimed shell ID.
func (a *actor) prepareControlDomain(in control.Request, owner coreprotocol.Owner) (func(context.Context) control.Result, func(control.Result) control.Result, bool) {
	if in.CommandID == coreprotocol.AgentCompact {
		return a.prepareControlCompact(in)
	}
	if requestsShellAccess(in.CommandID) {
		root, err := a.controlDomainRoot(context.Background(), in)
		if err != nil {
			return controlFailure(in, control.Denied, err.Error())
		}
		return a.prepareAccessControl(in, root, "")
	}
	if in.CommandID == control.DomainOutput {
		var args struct {
			Page inspect.Request `json:"page"`
		}
		if err := controlDecode(in.Input, &args); err != nil {
			return controlFailure(in, control.Invalid, err.Error())
		}
		key := control.OutputOwner(in, control.ShellOwner(owner))
		return func(ctx context.Context) control.Result {
			return control.ContinueOutput(ctx, &a.runtime.inspections, key, in, args.Page)
		}, nil, true
	}
	if run, apply, handled := a.prepareControlDiagnostics(in, owner); handled {
		return run, apply, true
	}
	if in.CommandID == coreprotocol.SessionPin {
		var input struct {
			SessionID string `json:"session_id"`
			Pinned    *bool  `json:"pinned"`
		}
		if err := controlDecode(in.Input, &input); err != nil {
			return controlFailure(in, control.Invalid, err.Error())
		}
		if input.Pinned == nil || input.SessionID == "" || in.Target.ResourceID != "" && in.Target.ResourceID != input.SessionID {
			return controlFailure(in, control.Invalid, "session.pin: session_id and pinned required for the exact resource")
		}
		pin, err := a.ws.PrepareSessionPin(input.SessionID, *input.Pinned)
		if err != nil {
			return controlFailure(in, control.Unavailable, err.Error())
		}
		return func(ctx context.Context) control.Result {
				if err := pin(ctx); err != nil {
					return failedControl(in, control.OperationFailed, err.Error())
				}
				return control.Result{RequestID: in.ID, OperationID: in.ID, State: control.Committed, ResourceIDs: []string{input.SessionID}, Output: controlJSON(input)}
			}, func(out control.Result) control.Result {
				if out.State == control.Committed {
					a.queueState(coreprotocol.TopicRegistry)
				}
				return out
			}, true
	}
	if in.CommandID == "session.clear_preview" || in.CommandID == "session.clear" {
		return a.prepareClearControl(in, owner)
	}
	if in.CommandID == "history.saved_prompts" || in.CommandID == "history.remove_saved_prompt" {
		return a.prepareSavedPromptControl(in)
	}
	if in.CommandID == "history.prompts" {
		return a.preparePromptHistory(in, owner)
	}
	if in.CommandID == "history.transcript" {
		return a.prepareTranscriptHistory(in, owner)
	}
	if in.CommandID == "diagnostics.sqlite" {
		return a.prepareSQLiteInspection(in, owner)
	}
	if in.CommandID == controlGitCommit || in.CommandID == controlGitPush {
		return a.prepareControlGit(in, owner)
	}
	if in.CommandID == "lsp.restart" || in.CommandID == "lsp.recheck" {
		return a.prepareControlLSP(in, owner)
	}
	if strings.HasPrefix(in.CommandID, "execution.") {
		return a.prepareControlExecution(in, owner)
	}
	if strings.HasPrefix(in.CommandID, "capabilities.") {
		return a.prepareControlCapabilities(in, owner)
	}
	if in.CommandID == "accounts.usage" {
		return a.prepareAccountUsage(in)
	}
	if in.CommandID == "accounts.list" {
		return a.prepareControlAccounts(in)
	}
	if strings.HasPrefix(in.CommandID, "openrouter.") {
		return a.prepareControlOpenRouter(in, owner)
	}
	if in.CommandID == "settings.fields" {
		return a.prepareControlSettingsFields(in)
	}
	if in.CommandID == "settings.get" || in.CommandID == "settings.set" || in.CommandID == "settings.reset" {
		return a.prepareControlSettings(in, owner)
	}
	methods := map[string]string{
		"document.reload":      coreprotocol.DocumentReload,
		"code_tools.inventory": coreprotocol.ReadCodeToolInventory,
		"session.list":         coreprotocol.ListSessions,
		"notebook.events":      coreprotocol.DocumentRead,
		"notebook.inspect":     coreprotocol.DocumentRead, "notebook.read": coreprotocol.DocumentRead,
		"notebook.edit": coreprotocol.DocumentEdit,
		"document.open": coreprotocol.DocumentOpen, "document.read": coreprotocol.DocumentRead,
		"document.new": coreprotocol.DocumentCreateUntitled, "document.open_untitled": coreprotocol.DocumentOpenUntitled,
		"document.save_untitled": coreprotocol.DocumentSaveUntitled,
		"document.edit":          coreprotocol.DocumentEdit, "document.save": coreprotocol.DocumentSave,
		"document.undo": coreprotocol.DocumentUndo, "document.redo": coreprotocol.DocumentRedo, "document.format": coreprotocol.DocumentFormat,
		"terminal.list": coreprotocol.TerminalList, "terminal.create": coreprotocol.TerminalCreate,
		"terminal.rows": coreprotocol.TerminalRows, "terminal.output": coreprotocol.TerminalOutput, "terminal.wait": coreprotocol.TerminalWait, "terminal.input": coreprotocol.TerminalInput,
		"terminal.status": coreprotocol.TerminalStatus, "terminal.process": coreprotocol.TerminalProcess,
		"terminal.control": coreprotocol.TerminalControl, "terminal.release": coreprotocol.TerminalRelease, "terminal.close": coreprotocol.TerminalClose,
		"files.list": coreprotocol.FilesBrowse, "files.read": coreprotocol.FilesRead,
		"files.search": coreprotocol.FilesSearch, "files.create": coreprotocol.FilesCreate,
		"files.rename": coreprotocol.FilesRename, "files.delete": coreprotocol.FilesDelete,
		"git.snapshot": coreprotocol.GitSnapshot, "git.review": coreprotocol.GitCompare,
		"git.lfs":            coreprotocol.GitLFS,
		"git.stage_reviewed": coreprotocol.GitStageReviewed, "git.discard_preview": coreprotocol.PreviewGitDiscard,
		"git.discard_reviewed": coreprotocol.DiscardGitReviewed,
	}
	method, known := methods[in.CommandID]
	if !known {
		return nil, nil, false
	} // session lifecycle is gateway-owned.
	request := coreprotocol.Request{ID: in.ID, Owner: owner, WorkspaceID: in.Target.WorkspaceID, Method: method, Payload: in.Input, JSON: true}
	if owner.ClientID == "" || owner.Epoch == 0 {
		return controlFailure(in, control.Invalid, "trusted caller owner is required")
	}
	// Target resource and payload identity must agree; neither is a fallback for
	// the other. Revisions stay in their typed owner requests.
	var identity struct {
		ID       string  `json:"id"`
		Revision *uint64 `json:"revision"`
	}
	_ = json.Unmarshal(in.Input, &identity)
	if identity.ID == "" {
		switch in.CommandID {
		case "terminal.input", "terminal.process":
			identity.ID = terminalMutationTarget(in)
		case "terminal.release":
			var lease terminalruntime.Lease
			if json.Unmarshal(in.Input, &lease) == nil {
				identity.ID = lease.TerminalID
			}
		case "terminal.wait":
			var wait terminalruntime.OutputWait
			if json.Unmarshal(in.Input, &wait) == nil && len(wait.IDs) == 1 {
				identity.ID = wait.IDs[0]
			}
		}
	}
	if in.Target.ResourceID != "" && identity.ID != in.Target.ResourceID {
		return controlFailure(in, control.Invalid, "resource target differs from input identity")
	}
	if in.Preconditions.Revision != nil && (identity.Revision == nil || *identity.Revision != *in.Preconditions.Revision) {
		return controlFailure(in, control.Stale, "revision precondition differs from typed input")
	}
	root, err := a.controlDomainRoot(context.Background(), in)
	if err != nil {
		return controlFailure(in, control.Denied, err.Error())
	}
	switch method {
	case coreprotocol.TerminalControl, coreprotocol.TerminalInput, coreprotocol.TerminalClose, coreprotocol.TerminalProcess:
		if identity.ID == "" || terminalMutationTarget(in) != identity.ID {
			return controlFailure(in, control.Invalid, "Use the exact terminal ID or lease.")
		}
		if info, ok := a.ws.TermMgr.Get(identity.ID); ok && info.Access {
			if run, apply, handled := a.prepareAccessControl(in, root, identity.ID); handled {
				return run, apply, true
			}
		}
	}
	if in.CommandID == "git.review" || in.CommandID == "git.stage_reviewed" {
		return a.prepareControlGitReview(in, request, root)
	}
	request, paths, err := a.controlDomainPaths(request, root)
	if err != nil {
		if errors.Is(err, document.ErrNotFound) {
			return controlFailure(in, control.Unavailable, err.Error())
		}
		return controlFailure(in, control.Denied, err.Error())
	}
	if in.CommandID == "session.list" {
		// Capture only the immutable listing owner, not live session maps.
		root, db, logger := a.ws.RootPath, a.ws.WorkspaceDB, a.ws.Logger
		return wrapControlOperation(in, func(context.Context) coreprotocol.Response {
			reader := &workspace.Workspace{RootPath: root, WorkspaceDB: db, Logger: logger}
			return rpccall.Respond(request, coreprotocol.SessionRegistry(reader.ListSessions()))
		}, nil)
	}
	var run func(context.Context) coreprotocol.Response
	var handled bool
	var apply func(coreprotocol.Response) error
	if in.CommandID == "notebook.events" {
		run, handled = a.prepareNotebookEvents(request), true
	} else if strings.HasPrefix(in.CommandID, "notebook.") {
		run, handled = a.prepareNotebookControl(request, in.CommandID), true
	} else if run, handled = a.prepareResource(request); handled {
		apply = func(result coreprotocol.Response) error { a.applyResource(request, result); return nil }
	} else {
		if run, handled = a.prepareFilesAtRoot(request, root, in.Target.ExecutionID); !handled {
			run, handled = a.prepareServiceAtRoot(request, root)
			apply = func(result coreprotocol.Response) error { a.applyService(request, result); return nil }
		}
	}
	if !handled {
		return nil, nil, false
	}
	operation := run
	run = func(ctx context.Context) coreprotocol.Response {
		actual, err := a.controlDomainRoot(ctx, in)
		if err != nil || actual != root {
			return rpccall.Fault(request, "ownership_blocked", "execution authority changed before effect")
		}
		// Re-resolve document identity immediately before the effect; relocation
		// may have changed its path since actor preparation.
		_, currentPaths, err := a.controlDomainPaths(request, root)
		if err != nil {
			return rpccall.FaultOf(request, "ownership_blocked", err)
		}
		if len(currentPaths) != 0 {
			paths = currentPaths
		}
		release, err := a.controlDomainClaims(ctx, in, paths)
		if err != nil {
			return rpccall.FaultOf(request, "ownership_blocked", err)
		}
		defer release()
		return operation(ctx)
	}
	return wrapControlOperation(in, run, apply)
}

func controlFailure(in control.Request, code control.FaultCode, message string) (func(context.Context) control.Result, func(control.Result) control.Result, bool) {
	return func(context.Context) control.Result {
		return control.Result{RequestID: in.ID, OperationID: in.ID, State: control.Failed, Fault: &control.Fault{Code: code, Message: message}}
	}, nil, true
}

// Retain the exact typed receipt privately. The gateway calls apply on the
// actor; no caller-supplied result can manufacture a settings publication.
func wrapControlOperation(in control.Request, run func(context.Context) coreprotocol.Response, apply func(coreprotocol.Response) error) (func(context.Context) control.Result, func(control.Result) control.Result, bool) {
	var mu sync.Mutex
	var once sync.Once
	var receipt coreprotocol.Response
	work := func(ctx context.Context) control.Result {
		mu.Lock()
		defer mu.Unlock()
		once.Do(func() {
			if ctx.Err() != nil {
				receipt = coreprotocol.Response{Error: &coreprotocol.Fault{Code: "cancelled", Message: "control operation cancelled"}}
				return
			}
			receipt = run(ctx)
			// The file RPC contract returns a typed failed operation as data. The
			// semantic control result must not mistake that domain failure for a
			// committed effect, while ordinary RPC consumers keep their contract.
			if strings.HasPrefix(in.CommandID, "files.") && receipt.Error == nil {
				if operation, ok := resultValue[coreprotocol.FileOperationResult](receipt); ok && operation.Error != nil {
					receipt.Error = coreprotocol.NewFault("operation_failed", operation.Error)
				}
			}
		})
		// The semantic control output is the typed result as a JSON document.
		value := receipt.Value
		if rows, ok := resultValue[terminalruntime.Projection](receipt); ok && in.CommandID == "terminal.rows" {
			var request coreprotocol.TerminalRowsRequest
			if err := json.Unmarshal(in.Input, &request); err == nil {
				page, err := projectTerminalText(rows, request.TextOffset, request.Styles)
				if err != nil {
					receipt.Error = coreprotocol.NewFault("invalid_request", err)
				} else {
					value = page
				}
			}
		}
		var output json.RawMessage
		if value != nil {
			output, _ = json.Marshal(value)
		}
		out := control.Result{RequestID: in.ID, OperationID: in.ID, State: control.Committed, Output: output}
		if in.Target.ResourceID != "" {
			out.ResourceIDs = []string{in.Target.ResourceID}
		}
		var identity struct {
			ID          string `json:"id"`
			OperationID string `json:"operation_id"`
		}
		if json.Unmarshal(output, &identity) == nil {
			for _, id := range []string{identity.ID, identity.OperationID} {
				if id != "" && (len(out.ResourceIDs) == 0 || out.ResourceIDs[0] != id) {
					out.ResourceIDs = append(out.ResourceIDs, id)
				}
			}
		}
		if receipt.Error != nil {
			code := control.OperationFailed
			switch receipt.Error.Code {
			case "stale_revision":
				code = control.Stale
			case "ownership_blocked":
				code = control.Denied
			case "invalid_request":
				code = control.Invalid
			case "session_missing", "settings_unavailable", "unavailable":
				code = control.Unavailable
			}
			out.State, out.Output, out.Fault = control.Failed, nil, &control.Fault{Code: code, Message: receipt.Error.Message}
		}
		return out
	}
	var publish func(control.Result) control.Result
	if apply != nil {
		var applied sync.Once
		var publicationErr error
		publish = func(result control.Result) control.Result {
			mu.Lock()
			defer mu.Unlock()
			if result.RequestID == in.ID && result.OperationID == in.ID && result.State == control.Committed && receipt.Error == nil && receipt.ID == in.ID {
				applied.Do(func() { publicationErr = apply(receipt) })
			}
			if publicationErr != nil {
				result.State = control.Partial
				result.Fault = &control.Fault{Code: control.OperationFailed, Message: "effect committed but publication failed: " + publicationErr.Error()}
			}
			return result
		}
	}
	return work, publish, true
}

// terminalText is the terminal.rows control result: plain text lines instead
// of styled cells, so one bounded call reads a whole screen. Shells keep the
// cell projection through the terminal RPC.
type terminalText struct {
	Info                                 terminalruntime.Info
	Start, Total, Cols, Rows             int
	Lines                                []string
	WrappedLines                         []int                `json:",omitempty"`
	StyleRuns                            [][]terminalStyleRun `json:",omitempty"`
	More                                 bool                 `json:",omitempty"`
	NextStart                            int                  `json:",omitempty"`
	NextTextOffset                       int                  `json:",omitempty"`
	Cursor                               terminalvt.Cursor
	AltScreen, BracketedPaste            bool
	HistoryEpoch, HistoryBase, ReadOrder uint64
	Generation                           uint64
	Error                                string `json:",omitempty"`
}

func projectTerminalText(p terminalruntime.Projection, offset int, styles bool) (terminalText, error) {
	g := p.Grid
	out := terminalText{Info: p.Info, Start: g.Start, Total: g.Total, Cols: g.Cols, Rows: g.GridRows, Lines: []string{},
		Cursor: g.Cursor, AltScreen: g.Modes.AltScreen, BracketedPaste: g.Modes.BracketedPaste,
		HistoryEpoch: g.HistoryEpoch, HistoryBase: g.HistoryBase, ReadOrder: g.ReadSequence, Generation: p.Generation, Error: p.Error}
	lines := g.Lines()
	if offset < 0 || offset > 0 && (len(lines) == 0 || offset >= len(lines[0]) || !utf8.RuneStart(lines[0][offset])) {
		return terminalText{}, usertext.InputError("Use the text offset from the same terminal row page.")
	}
	// Budget exact JSON string bytes, leaving space for the receipt metadata.
	// Pathological single rows page at rune boundaries rather than truncating.
	remaining := control.MaxValueBytes * 3 / 4
	for i, line := range lines {
		from := 0
		if i == 0 {
			from = offset
			line = line[from:]
		}
		end := len(line)
		for {
			part := line[:end]
			encoded, _ := json.Marshal(part)
			cost := len(encoded) + 2
			var runs []terminalStyleRun
			if styles {
				runs = terminalStyles(g.Cells[i], from, from+end)
				encoded, _ = json.Marshal(runs)
				cost += len(encoded) + 2
			}
			if cost <= remaining {
				out.Lines = append(out.Lines, part)
				if styles {
					out.StyleRuns = append(out.StyleRuns, runs)
				}
				if end == len(line) && i < len(g.Wrapped) && g.Wrapped[i] {
					out.WrappedLines = append(out.WrappedLines, i)
				}
				remaining -= cost
				if end < len(line) {
					out.More = true
					out.NextStart = g.Start + i
					out.NextTextOffset = from + end
				}
				break
			}
			if len(out.Lines) > 0 {
				out.More = true
				out.NextStart = g.Start + i
				break
			}
			// A single row can exceed the receipt even without style. Commit a
			// prefix at a rune boundary and retain the exact following offset.
			end = max(1, end/2)
			for end < len(line) && !utf8.RuneStart(line[end]) {
				end++
			}
		}
		if out.More {
			break
		}
	}
	return out, nil
}

// Runs are half-open UTF-8 byte offsets within one returned line, followed by
// packed RGB foreground/background (-1 for default) and six style bits.
type terminalStyleRun [5]int

func terminalStyles(cells []terminalvt.Cell, from, until int) []terminalStyleRun {
	rgb := func(color terminalvt.Color) int {
		if !color.Explicit {
			return -1
		}
		return int(color.R)<<16 | int(color.G)<<8 | int(color.B)
	}
	var runs []terminalStyleRun
	at := 0
	for _, cell := range cells {
		width := len(cell.Text)
		if width == 0 && cell.Width > 0 {
			width = 1
		}
		start, end := max(at, from), min(at+width, until)
		at += width
		if start >= end {
			if at >= until {
				break
			}
			continue
		}
		fg, bg := rgb(cell.FG), rgb(cell.BG)
		flags := 0
		for i, on := range []bool{cell.Style.Bold, cell.Style.Faint, cell.Style.Italic, cell.Style.Underline, cell.Style.Strikethrough, cell.Style.Inverse} {
			if on {
				flags |= 1 << i
			}
		}
		if fg == -1 && bg == -1 && flags == 0 {
			continue
		}
		if len(runs) > 0 {
			last := &runs[len(runs)-1]
			if last[1] == start-from && last[2] == fg && last[3] == bg && last[4] == flags {
				last[1] = end - from
				continue
			}
		}
		runs = append(runs, terminalStyleRun{start - from, end - from, fg, bg, flags})
	}
	return runs
}
