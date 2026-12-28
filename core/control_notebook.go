package core

import (
	"context"
	"crude/types/usertext"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"unicode/utf8"

	"crude/core/coreprotocol"
	"crude/core/internal/rpccall"
	"crude/text/nbformat"
	"crude/types/control"
	"crude/workspace/document"
	"crude/workspace/kernelruntime"
)

// Notebook operations use the document resource lane, checkout check, claims
// and trusted author of document.edit. Parse only on the worker. Cell keys
// (including generated ones) are meaningful within the inspected revision.
func (a *actor) prepareNotebookControl(req coreprotocol.Request, command string) func(context.Context) coreprotocol.Response {
	docs := a.ws.LiveDocuments
	return func(ctx context.Context) coreprotocol.Response {
		var in struct {
			ID       string            `json:"id"`
			Revision *uint64           `json:"revision"`
			Cell     string            `json:"cell"`
			Offset   int               `json:"offset"`
			Limit    int               `json:"limit"`
			Output   *int              `json:"output"`
			MIME     string            `json:"mime"`
			Action   string            `json:"action"`
			Source   *string           `json:"source"`
			Type     nbformat.CellType `json:"type"`
			To       *int              `json:"to"`
		}
		invalid := func(err error) coreprotocol.Response { return rpccall.FaultOf(req, "invalid_request", err) }
		if err := controlDecode(req.Payload, &in); err != nil {
			return invalid(err)
		}
		if in.ID == "" || in.Offset < 0 || in.Limit < 0 || in.Limit > 128 || (command != "notebook.inspect" || in.Offset > 0) && in.Revision == nil {
			return invalid(usertext.InputError("Supply the document ID and the inspected revision."))
		}
		snap, err := docs.Snapshot(in.ID)
		if err != nil {
			return rpccall.FaultOf(req, "unavailable", err)
		}
		if in.Revision != nil && *in.Revision != snap.Revision {
			return rpccall.FaultOf(req, "stale_revision", usertext.InputError("The notebook changed. Inspect it again."))
		}
		nb, err := nbformat.Parse(snap.Text)
		if err != nil {
			return invalid(err)
		}
		out := map[string]any{"id": snap.ID, "revision": snap.Revision}
		success := func() coreprotocol.Response { return coreprotocol.Response{ID: req.ID, Value: out} }
		if command == "notebook.inspect" {
			if in.Limit == 0 {
				in.Limit = 32
			}
			if in.Offset > len(nb.Cells) {
				return invalid(usertext.InputError("The offset is outside the notebook."))
			}
			end := min(len(nb.Cells), in.Offset+in.Limit)
			cells := make([]map[string]any, 0, end-in.Offset)
			for i, c := range nb.Cells[in.Offset:end] {
				cells = append(cells, map[string]any{"cell": c.Key(), "index": in.Offset + i, "type": c.Type, "execution_count": c.ExecutionCount, "outputs": len(c.Outputs), "source_bytes": len(c.Source()), "preview": notebookChunk(c.Source(), 180)})
			}
			out["cells"], out["total"], out["language"], out["dirty"], out["conflict"] = cells, len(nb.Cells), nb.Language(), snap.Dirty, snap.Conflict
			if end < len(nb.Cells) {
				out["next"] = end
			}
			return success()
		}
		i := nb.CellIndex(in.Cell)
		emptyInsert := len(nb.Cells) == 0 && in.Cell == "" && command == "notebook.edit" && in.Action == "insert_after"
		if i < 0 && !emptyInsert {
			return invalid(usertext.InputError("The cell is not in this revision. Inspect the notebook again."))
		}
		out["cell"] = in.Cell
		if command == "notebook.read" {
			c := nb.Cells[i]
			text := c.Source()
			if in.Output != nil {
				if *in.Output < 0 || *in.Output >= len(c.Outputs) {
					return invalid(usertext.InputError("The output index is outside the cell."))
				}
				o := c.Outputs[*in.Output]
				out["type"], out["name"], out["formats"] = o.Type, o.Name, o.MIMETypes()
				text = o.Text
				if o.Type == nbformat.OutputError {
					text = o.EName + ": " + o.EValue + "\n" + strings.Join(o.Traceback, "\n")
				}
				if in.MIME != "" {
					if value, ok := o.DataText(in.MIME); ok {
						text = value
					} else if raw, ok := o.JSON(in.MIME); ok {
						text = string(raw)
					} else {
						return invalid(usertext.InputError("Choose a format from this output."))
					}
				} else if plain, ok := o.DataText("text/plain"); ok {
					text = plain
				}
			} else if in.MIME != "" {
				return invalid(usertext.InputError("Choose an output before a format."))
			}
			if in.Offset > len(text) || in.Offset < len(text) && !utf8.RuneStart(text[in.Offset]) {
				return invalid(usertext.InputError("Use the returned byte offset."))
			}
			chunk := notebookChunk(text[in.Offset:], 8192)
			out["text"], out["bytes"] = chunk, len(text)
			if next := in.Offset + len(chunk); next < len(text) {
				out["next"] = next
			}
			return success()
		}
		if snap.Conflict || snap.Removed {
			return rpccall.FaultOf(req, "stale_revision", usertext.InputError("Resolve the file conflict first."))
		}
		switch in.Action {
		case "replace":
			if in.Source == nil {
				return invalid(usertext.InputError("Supply the new cell source."))
			}
			nb.Cells[i].SetSource(*in.Source)
		case "insert_after", "insert_before":
			if in.Source == nil || !in.Type.Known() {
				return invalid(usertext.InputError("Supply a cell type and source."))
			}
			if in.Action == "insert_after" {
				i++
			}
			var added *nbformat.Cell
			added, err = nb.InsertCell(i, in.Type, *in.Source)
			if err == nil {
				out["cell"] = added.Key()
			}
		case "move":
			if in.To == nil {
				return invalid(usertext.InputError("Supply the destination index."))
			}
			err = nb.MoveCell(i, *in.To)
		case "delete":
			err = nb.DeleteCell(i)
		case "clear_outputs":
			if nb.Cells[i].Type != nbformat.CellCode {
				return invalid(usertext.InputError("Choose a code cell."))
			}
			nb.Cells[i].ClearOutputs()
			nb.Cells[i].ExecutionCount = nil
		case "set_type":
			err = nb.SetCellType(i, in.Type)
		default:
			return invalid(usertext.InputError("Choose a notebook edit action."))
		}
		if err != nil {
			return invalid(err)
		}
		before, after := string(snap.Text), string(nb.Marshal())
		if before == after {
			return success()
		}
		if ctx.Err() != nil {
			return rpccall.FaultOf(req, "cancelled", ctx.Err())
		}
		change := document.Change{DocumentID: in.ID, RequestID: req.ID, Owner: document.Owner{ClientID: req.Owner.ClientID, Epoch: req.Owner.Epoch}, BaseRevision: snap.Revision, GroupID: req.ID, Edits: []document.Edit{document.MinimalEdit(before, after)}}
		receipt, err := docs.Apply(change)
		if errors.Is(err, document.ErrRevision) {
			return rpccall.FaultOf(req, "stale_revision", err)
		}
		if err != nil {
			return rpccall.FaultOf(req, "resource_failed", err)
		}
		out["revision"] = receipt.Revision
		return success()
	}
}

func notebookChunk(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// checkNotebookExecution rejects a lagging shell and checks file ownership
// before admitting work that can write outputs to the shared document.
func (a *actor) checkNotebookExecution(ctx context.Context, in control.Request) (func(), *control.Fault) {
	var args struct {
		Revision *uint64 `json:"document_revision"`
	}
	if json.Unmarshal(in.Input, &args) != nil || args.Revision == nil || in.Target.ResourceID == "" {
		return nil, &control.Fault{Code: control.Invalid, Message: "Supply the notebook document and revision."}
	}
	root, err := a.controlDomainRoot(ctx, in)
	if err != nil || root != a.ws.RootPath || in.Target.ExecutionID != "" {
		return nil, &control.Fault{Code: control.Denied, Message: "The kernel belongs to another workspace."}
	}
	snap, err := a.ws.LiveDocuments.Snapshot(in.Target.ResourceID)
	if err != nil || snap.Revision != *args.Revision || snap.Path == "" || snap.Conflict || snap.Removed {
		return nil, &control.Fault{Code: control.Stale, Message: "The shared notebook changed. Inspect it again."}
	}
	path, err := controlCheckedPath(root, snap.Path, false)
	if err != nil {
		return nil, &control.Fault{Code: control.Denied, Message: err.Error()}
	}
	release, err := a.controlDomainClaims(ctx, in, []string{path})
	if err != nil {
		return nil, &control.Fault{Code: control.Denied, Message: err.Error()}
	}
	return release, nil
}

// prepareNotebookEvents observes the kernel without joining writer election.
// A bounded wait runs outside the document lane so output can be committed.
func (a *actor) prepareNotebookEvents(req coreprotocol.Request) func(context.Context) coreprotocol.Response {
	docs, kernels, stopping := a.ws.LiveDocuments, a.ws.Kernels, a.ctx
	return func(ctx context.Context) coreprotocol.Response {
		var in struct {
			ID         string  `json:"id"`
			Kernel     string  `json:"kernel_id"`
			Generation uint64  `json:"generation"`
			After      *uint64 `json:"after"`
			Wait       int     `json:"wait_ms"`
		}
		if err := controlDecode(req.Payload, &in); err != nil || in.After == nil || in.Kernel == "" || in.Generation == 0 || in.Wait < 0 || in.Wait > 20000 {
			return rpccall.FaultOf(req, "invalid_request", usertext.InputError("Use the kernel ID, generation and event sequence from notebook.status."))
		}
		snap, err := docs.Snapshot(in.ID)
		if err != nil || snap.Path == "" || kernels == nil {
			return rpccall.FaultOf(req, "unavailable", usertext.InputError("Open the notebook and check its kernel."))
		}
		matches := func(info kernelruntime.Info) bool {
			return info.ID == in.Kernel && info.Generation == in.Generation && info.Notebook == snap.Path
		}
		if !slices.ContainsFunc(kernels.List(), matches) {
			return rpccall.FaultOf(req, "stale_revision", usertext.InputError("The kernel changed. Read notebook.status again."))
		}
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		if stopping != nil {
			stop := context.AfterFunc(stopping, cancel)
			defer stop()
		}
		page, err := kernels.Events(ctx, kernelruntime.EventsRequest{Kernel: in.Kernel, After: *in.After, Limit: 64, WaitMs: in.Wait})
		if err != nil {
			return rpccall.FaultOf(req, "unavailable", err)
		}
		if !matches(page.Info) {
			return rpccall.FaultOf(req, "stale_revision", usertext.InputError("The kernel changed. Read notebook.status again."))
		}
		return coreprotocol.Response{ID: req.ID, Value: notebookEvents(page)}
	}
}

// Only event identities and state cross this boundary. Output belongs to
// notebook.read. Raw content, stdin, server credentials and owners stay private.
func notebookEvents(page kernelruntime.EventsPage) map[string]any {
	events := make([]map[string]any, 0, len(page.Events))
	for _, ev := range page.Events {
		if ev.Generation != page.Info.Generation {
			continue
		}
		events = append(events, map[string]any{"seq": ev.Seq, "run_id": ev.RunID, "cell": ev.CellID, "state": ev.State, "type": ev.MsgType, "execution_count": ev.ExecutionCount})
	}
	return map[string]any{"events": events, "state": page.Info.State, "next": page.Next, "truncated": page.Truncated, "generation": page.Info.Generation}
}
