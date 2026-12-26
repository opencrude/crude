package turnloop

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"crude/agent/memory"
	rootprompt "crude/agent/prompt"
	"crude/agent/provider"
	"crude/agent/tools"
	commandtypes "crude/types/command"
	"crude/types/insight"
	"crude/types/toolresult"
)

// workOperandRunes bounds one action label. The exact call stays in the
// transcript; the record only has to say which call it was.
const workOperandRunes = 160

// buildWorkRecord returns the record for a checkpoint of source: the newest
// earlier record, updated with every reply and tool call after it. Nothing
// comes from model-written text, so the record survives any summary.
func buildWorkRecord(source []provider.ChatMessage, root string) provider.WorkRecord {
	var record provider.WorkRecord
	start := 0
	for i, message := range slices.Backward(source) {
		if message.EffectiveOrigin() == provider.OriginCheckpoint && message.WorkRecord != nil {
			record = cloneWorkRecord(*message.WorkRecord)
			start = i + 1
			break
		}
	}
	for index, message := range source[start:] {
		if message.Role != "assistant" || message.EffectiveOrigin() == provider.OriginCheckpoint {
			continue
		}
		// A call's result follows its reply, before the next reply. Some
		// providers reuse call IDs across replies, so never look further.
		results := make(map[string]provider.ChatMessage)
		for _, next := range source[start+index+1:] {
			if next.Role == "assistant" {
				break
			}
			if next.Role == "tool" && next.ToolCallID != "" {
				results[next.ToolCallID] = next
			}
		}
		if model := message.ReplaySourceModel; model != "" {
			if last := len(record.Models) - 1; last >= 0 && record.Models[last].Model == model {
				record.Models[last].Replies++
			} else {
				record.Models = append(record.Models, provider.WorkModel{Model: model, Replies: 1})
			}
		}
		for _, call := range message.ToolCalls {
			result, found := results[call.ID]
			for _, leaf := range ToolCallLeaves(call, result, found) {
				outcome, succeeded := workOutcome(leaf.Name, leaf.Result, leaf.Found)
				if leaf.Unknown {
					outcome, succeeded = "unknown", false
				}
				changed, read := tools.FileOperands(leaf.Name, leaf.Arguments)
				operand := workOperand(leaf.Name, leaf.Arguments)
				if paths := slices.Concat(changed, read); len(paths) == 1 && operand == paths[0] {
					// The same file has the same name in every list.
					operand = workPath(root, operand)
				}
				record.Actions = append(record.Actions, provider.WorkAction{Tool: leaf.Name, Operand: operand, Outcome: outcome})
				if !succeeded {
					continue
				}
				for _, path := range changed {
					record.Changed = touchChanged(record.Changed, workPath(root, path), leaf.Name)
				}
				for _, path := range read {
					record.Read = touchRead(record.Read, workPath(root, path))
				}
				if leaf.Name == "capability_activate" {
					if id := tools.ExtractArg(leaf.Arguments, "id"); id != "" {
						record.Activated = touchRead(record.Activated, id)
					}
				}
			}
		}
	}
	return record
}

// ToolLeaf describes one actual operation and its own recorded outcome.
type ToolLeaf struct {
	Name, Arguments string
	Result          provider.ChatMessage
	Found           bool
	// Unknown marks a call in a parallel batch whose own result the context
	// no longer holds: the batch succeeding does not prove its calls did.
	Unknown bool
}

// ToolCallLeaves expands a parallel batch into the calls it ran, each with its
// own stored result while the message still carries the batch's results.
func ToolCallLeaves(call provider.ToolCall, result provider.ChatMessage, found bool) []ToolLeaf {
	if call.Function.Name != "multi_tool_use.parallel" {
		return []ToolLeaf{{Name: call.Function.Name, Arguments: call.Function.Arguments, Result: result, Found: found}}
	}
	var in tools.ParallelInput
	if json.Unmarshal([]byte(call.Function.Arguments), &in) != nil || len(in.Uses) == 0 {
		return []ToolLeaf{{Name: call.Function.Name, Arguments: call.Function.Arguments, Result: result, Found: found}}
	}
	var out tools.ParallelOutput
	if found && result.DisplayContent != "" {
		_ = json.Unmarshal([]byte(result.DisplayContent), &out)
	}
	leaves := make([]ToolLeaf, 0, len(in.Uses))
	for i, use := range in.Uses {
		leaf := ToolLeaf{Name: strings.TrimPrefix(use.Name, "functions."), Arguments: string(use.Parameters), Found: found, Unknown: found}
		if leaf.Name == "apply_patch" {
			if input := tools.ExtractArg(leaf.Arguments, "input"); input != "" {
				leaf.Arguments = input
			}
		}
		if i < len(out.Results) && out.Results[i] != nil && out.Results[i].Name == leaf.Name {
			value := out.Results[i]
			leaf.Result = provider.ChatMessage{Role: "tool", Content: provider.TextContent(value.Result), ToolError: value.Error, ToolOutcome: &value.Outcome}
			leaf.Unknown = false
		}
		leaves = append(leaves, leaf)
	}
	return leaves
}

// Outcome is how one call ended, as "exit 1", "failed" or "running", and
// whether it proves success.
func (l ToolLeaf) Outcome() (string, bool) { return workOutcome(l.Name, l.Result, l.Found) }

// workOutcome is the recorded outcome of one call. A command reports its exit
// code: a test run that exited 1 is not a success, and a started background
// job is not finished. Only a successful call proves that the files it names
// were changed or read, or that a capability was activated.
func workOutcome(name string, result provider.ChatMessage, found bool) (string, bool) {
	if !found {
		return "no result", false
	}
	if outcome := result.ToolOutcome; outcome != nil && outcome.State != "" && outcome.State != toolresult.Succeeded {
		return string(outcome.State), false
	}
	if result.ToolError {
		return string(toolresult.Failed), false
	}
	if command, ok := tools.ParseCommandResult(name, result.ContentString()); ok {
		if command.ExitCode != nil {
			return fmt.Sprintf("exit %d", *command.ExitCode), *command.ExitCode == 0
		}
		if status := command.OutputDescriptor.Status; status != "" {
			// A started job proves nothing yet; its settle notice will.
			return string(status), status != commandtypes.Running
		}
	}
	return string(toolresult.Succeeded), true
}

// workOperand is the call's operand label from the one argument-summary
// authority: first line only, secrets redacted, bounded.
func workOperand(name, arguments string) string {
	label := tools.SummarizeArgs(name, arguments)
	if line, _, cut := strings.Cut(label, "\n"); cut {
		label = line + " …"
	}
	label = memory.Redact(strings.TrimSpace(label))
	if utf8.RuneCountInString(label) > workOperandRunes {
		runes := []rune(label)
		label = string(runes[:workOperandRunes]) + "…"
	}
	return label
}

// workPath names a path relative to the agent's working directory when it is
// inside it, with forward slashes, so one file has one entry.
func workPath(root, path string) string {
	clean := filepath.Clean(path)
	if root != "" && filepath.IsAbs(clean) {
		if rel, err := filepath.Rel(root, clean); err == nil && filepath.IsLocal(rel) {
			clean = rel
		}
	}
	return filepath.ToSlash(clean)
}

// touchChanged moves path to the front, adding the operation that changed it.
func touchChanged(files []provider.WorkFile, path, operation string) []provider.WorkFile {
	file := provider.WorkFile{Path: path}
	if i := slices.IndexFunc(files, func(f provider.WorkFile) bool { return f.Path == path }); i >= 0 {
		file = files[i]
		files = slices.Delete(files, i, i+1)
	}
	if !slices.Contains(file.Operations, operation) {
		file.Operations = append(slices.Clone(file.Operations), operation)
	}
	file.Count++
	return slices.Insert(files, 0, file)
}

func touchRead(paths []string, path string) []string {
	if i := slices.Index(paths, path); i >= 0 {
		paths = slices.Delete(paths, i, i+1)
	}
	return slices.Insert(paths, 0, path)
}

func cloneWorkRecord(record provider.WorkRecord) provider.WorkRecord {
	record.Models = slices.Clone(record.Models)
	record.Changed = slices.Clone(record.Changed)
	for i := range record.Changed {
		record.Changed[i].Operations = slices.Clone(record.Changed[i].Operations)
	}
	record.Activated = slices.Clone(record.Activated)
	record.Read = slices.Clone(record.Read)
	record.Actions = slices.Clone(record.Actions)
	return record
}

// fitWorkRecord keeps the newest entries that fit budget, in order of value:
// who wrote the history, the capabilities it activated, the latest calls (at
// most a quarter of the space, so they cannot crowd out files), the
// repository's changes, then the files the agent changed and read. It counts what it leaves out; the transcript keeps
// every entry.
func fitWorkRecord(record provider.WorkRecord, tree *insight.WorkingTreeEvidence, budget int, model string) (provider.WorkRecord, rootprompt.WorkRecordView, bool) {
	fitted := provider.WorkRecord{Omitted: record.Omitted}
	view := rootprompt.WorkRecordView{}
	if tree != nil {
		view.Tree = &rootprompt.WorkRecordTree{Available: tree.Available, Branch: tree.Branch}
	}
	used := provider.EstimateTokens(rootprompt.WorkRecord(view), model)
	if used > budget {
		return provider.WorkRecord{}, rootprompt.WorkRecordView{}, false
	}
	take := func(cost, limit int) bool {
		if used+cost > limit {
			return false
		}
		used += cost
		return true
	}
	// Entries are separated by a few characters of punctuation.
	cost := func(parts ...string) int { return provider.EstimateTokens(strings.Join(parts, " "), model) + 2 }

	for i, m := range slices.Backward(record.Models) {

		if !take(cost(m.Model, fmt.Sprint(m.Replies)), budget) {
			fitted.Omitted += i + 1
			break
		}
		fitted.Models = append(fitted.Models, m)
	}
	slices.Reverse(fitted.Models)
	for i, id := range record.Activated {
		if !take(cost(id), budget) {
			fitted.Omitted += len(record.Activated) - i
			break
		}
		fitted.Activated = append(fitted.Activated, id)
	}

	actionLimit := used + max(0, budget-used)/4
	for i, a := range slices.Backward(record.Actions) {

		if !take(cost(a.Tool, a.Operand, a.Outcome), actionLimit) {
			fitted.Omitted += i + 1
			break
		}
		fitted.Actions = append(fitted.Actions, a)
	}
	slices.Reverse(fitted.Actions)

	if tree != nil && tree.Available {
		for i, change := range tree.Changes {
			if !take(cost(change.State, change.Path), budget) {
				view.Tree.Omitted = len(tree.Changes) - i
				break
			}
			view.Tree.Changes = append(view.Tree.Changes, rootprompt.WorkRecordChange{Path: change.Path, State: change.State})
		}
	}
	for i, file := range record.Changed {
		if !take(cost(file.Path, strings.Join(file.Operations, ", "), fmt.Sprint(file.Count)), budget) {
			fitted.Omitted += len(record.Changed) - i
			break
		}
		fitted.Changed = append(fitted.Changed, file)
	}
	for i, path := range record.Read {
		if !take(cost(path), budget) {
			fitted.Omitted += len(record.Read) - i
			break
		}
		fitted.Read = append(fitted.Read, path)
	}
	if len(fitted.Models)+len(fitted.Activated)+len(fitted.Actions)+len(fitted.Changed)+len(fitted.Read) == 0 && view.Tree == nil {
		return provider.WorkRecord{}, rootprompt.WorkRecordView{}, false
	}
	for _, m := range fitted.Models {
		view.Models = append(view.Models, rootprompt.WorkRecordModel{Model: m.Model, Replies: m.Replies})
	}
	for _, file := range fitted.Changed {
		view.Changed = append(view.Changed, rootprompt.WorkRecordFile{Path: file.Path, Operations: file.Operations, Count: file.Count})
	}
	view.Activated, view.Read = fitted.Activated, fitted.Read
	for _, a := range fitted.Actions {
		view.Actions = append(view.Actions, rootprompt.WorkRecordAction{Tool: a.Tool, Operand: a.Operand, Outcome: a.Outcome})
	}
	view.Omitted = fitted.Omitted
	return fitted, view, true
}

// workRecordMessage is the context-only message that carries the record. Its
// structured copy lets the next checkpoint extend the record exactly instead
// of reading it back from text.
func workRecordMessage(record provider.WorkRecord, view rootprompt.WorkRecordView) provider.ChatMessage {
	message := provider.NewTextMessage("user", rootprompt.WorkRecord(view))
	message.InternalID = provider.NewMessageID()
	message.Origin, message.Visibility = provider.OriginCheckpoint, provider.VisibilityContextOnly
	message.WorkRecord = &record
	return message
}
