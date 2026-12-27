package agentstate

import (
	"fmt"
	"maps"
	"strings"
	"time"

	"crude/workspace/transcript"

	"crude/agent/tools"
	"crude/types/attachment"
	"crude/types/conversation"
	"crude/types/toolresult"
)

// showReply projects a reply call. Its text is an assistant message and never
// a tool row; only a call that showed no text stays an ordinary, failed tool.
// complete reports that the text is whole, so it no longer grows.
func showReply(data map[string]any, complete bool, target *transcript.Conversation, effects *Effects) bool {
	if name, _ := data["name"].(string); name != "reply" {
		return false
	}
	id := replyCallID(data)
	text, _ := data["content"].(string)
	if text == "" {
		args, _ := data["args"].(string)
		text = ExtractArg(args, "content")
	}
	target.ShowReply(id, SanitizeForTerminal(text))
	if !target.ShowsReply(id) {
		return false
	}
	if complete {
		target.CompleteReply(id)
	}
	effects.setStatus("Receiving response")
	return true
}

func replyCallID(data map[string]any) string {
	id, _ := data["internal_id"].(string)
	if id == "" {
		id, _ = data["tool_id"].(string)
	}
	return id
}

func (a *State) handleToolCallStreaming(evt Event, target *transcript.Conversation, effects *Effects) {
	origData, ok := evt.Data.(map[string]any)
	if !ok {
		return
	}
	toolID, _ := origData["tool_id"].(string)
	internalID, _ := origData["internal_id"].(string)
	name, _ := origData["name"].(string)
	// The first event of a reply names the call before its text arrives.
	whole, _ := origData["complete"].(bool)
	if name == "" || showReply(origData, whole, target, effects) || name == "reply" {
		return
	}
	path, _ := origData["path"].(string)
	command, _ := origData["command"].(string)
	urlStr, _ := origData["url"].(string)
	query, _ := origData["query"].(string)
	source, _ := origData["source"].(string)
	dest, _ := origData["destination"].(string)
	pattern, _ := origData["pattern"].(string)
	handle, _ := origData["handle"].(string)
	agentID, _ := origData["agent_id"].(string)
	runID, _ := origData["run_id"].(string)
	artifactID, _ := origData["artifact_id"].(string)
	seconds, _ := origData["seconds"].(string)

	var tgt string
	if name == "grep_files" && pattern != "" {
		tgt = fmt.Sprintf("\"%s\"", pattern)
		if path != "" && path != "." {
			tgt += " in " + path
		}
	} else {
		tgt = path
		if tgt == "" && command != "" {
			tgt = command
		}
		if tgt == "" && source != "" && dest != "" {
			tgt = source + " → " + dest
		} else if tgt == "" && source != "" {
			tgt = source
		}
		if tgt == "" && urlStr != "" {
			tgt = urlStr
		}
		if tgt == "" && query != "" {
			tgt = query
		}
		if tgt == "" && pattern != "" {
			tgt = pattern
		}
		if tgt == "" && handle != "" {
			if command != "" {
				tgt = command + " [" + handle + "]"
			} else {
				tgt = handle
			}
		}
		if tgt == "" && runID != "" {
			tgt = runID
		}
		if tgt == "" && agentID != "" {
			tgt = agentID
		}
		if tgt == "" && artifactID != "" {
			tgt = artifactID
		}
		if tgt == "" && seconds != "" {
			tgt = seconds + "s"
		}
	}

	contentLines := toInt(origData["content_lines"])
	oldLines := toInt(origData["old_lines"])
	newLines := toInt(origData["new_lines"])

	if contentLines == 0 && name == "publish_report" {
		if rawArgs, _ := origData["args"].(string); rawArgs != "" {
			if r := ExtractArg(rawArgs, "body"); r != "" {
				contentLines = strings.Count(r, "\n") + 1
			}
		}
	}

	if tgt == "" {
		if rawArgs, _ := origData["args"].(string); rawArgs != "" {
			switch name {
			case "write_file", "edit_file", "read_file", "delete_file", "list_directory":
				if p := ExtractArg(rawArgs, "path"); p != "" {
					tgt = p
				}
			case "move_file", "copy_file":
				s := ExtractArg(rawArgs, "source")
				d := ExtractArg(rawArgs, "destination")
				if s != "" && d != "" {
					tgt = s + " → " + d
				} else if s != "" {
					tgt = s
				}
			case "exec_command":
				if c := ExtractArg(rawArgs, "cmd"); c != "" {
					tgt = c
				}
			case "execute_command", "async_execute_command":
				if c := ExtractArg(rawArgs, "command"); c != "" {
					tgt = c
				}
			case "web_search", "arxiv_search":
				if q := ExtractArg(rawArgs, "query"); q != "" {
					tgt = fmt.Sprintf("\"%s\"", q)
				}
			case "web_fetch":
				if u := ExtractArg(rawArgs, "url"); u != "" {
					tgt = u
				}
			case "grep_files":
				if p := ExtractArg(rawArgs, "pattern"); p != "" {
					tgt = fmt.Sprintf("\"%s\"", p)
				}
			case "publish_report":
				tgt = ExtractArg(rawArgs, "summary")
			case "agent_control":
				tgt = ExtractArg(rawArgs, "agent_id")
			}
		}
	}

	if name == "read_file" && tgt != "" {
		offset := toInt(origData["offset"])
		limit := toInt(origData["limit"])
		if offset > 0 && limit > 0 {
			tgt = fmt.Sprintf("%s line %d-%d", tgt, offset, offset+limit-1)
		} else if offset > 0 {
			tgt = fmt.Sprintf("%s line %d+", tgt, offset)
		} else if limit > 0 {
			tgt = fmt.Sprintf("%s (first %d lines)", tgt, limit)
		}
	}

	data := make(map[string]any, len(origData)+4)
	maps.Copy(data, origData)
	data["target"] = tgt
	data["content_lines_int"] = int(contentLines)
	data["old_lines_int"] = int(oldLines)
	data["new_lines_int"] = int(newLines)

	effects.setStatus(toolOperationStatus(name, "preparing"))
	target.UpdateToolStreaming(toolID, internalID, name, data)
	if round, _ := origData["request_id"].(string); round != "" {
		target.SetToolRound(toolID, internalID, round)
	}
	if name == "multi_tool_use.parallel" {
		if input, _ := origData["batch_input"].(string); input != "" {
			target.SetToolInput(toolID, internalID, input, "")
		}
	}
}

func (a *State) handleToolCall(evt Event, target *transcript.Conversation, effects *Effects) {
	if data, ok := evt.Data.(map[string]any); ok {
		toolID, _ := data["tool_id"].(string)
		internalID, _ := data["internal_id"].(string)
		name, _ := data["name"].(string)
		if name == "" || showReply(data, true, target, effects) {
			return
		}
		args, _ := data["args"].(string)
		var argsCompact, direction string
		if name == "write_stdin" {
			argsCompact, direction = tools.StdinOperands(args)
		} else {
			argsCompact = SummarizeToolArgs(name, args)
		}
		switch direction {
		case tools.StdinRead:
			effects.setStatus("Reading output from " + argsCompact)
		case tools.StdinWrite:
			effects.setStatus("Sending input to " + argsCompact)
		default:
			effects.setStatus(ToolLabel(name, argsCompact))
		}
		target.UpdateToolCall(toolID, internalID, name, argsCompact)
		if round, _ := data["request_id"].(string); round != "" {
			target.SetToolRound(toolID, internalID, round)
		}
		if name == "execute_command" || name == "async_execute_command" {
			target.SetToolCommand(toolID, internalID, ExtractArg(args, "command"))
		}
		if name == "exec_command" {
			target.SetToolCommand(toolID, internalID, ExtractArg(args, "cmd"))
		}
		switch name {
		case "write_stdin":
			target.SetToolInput(toolID, internalID, direction, "")
		case "multi_tool_use.parallel":
			target.SetToolInput(toolID, internalID, args, "")
		case "grep_files":
			target.SetToolInput(toolID, internalID, ExtractArg(args, "pattern"), ExtractArg(args, "path"))
		case "web_search", "arxiv_search":
			target.SetToolInput(toolID, internalID, ExtractArg(args, "query"), "")
		case "web_fetch":
			target.SetToolInput(toolID, internalID, ExtractArg(args, "url"), "")
		default:
			if tools.RetainsStructuredToolInput(name) {
				target.SetToolInput(toolID, internalID, args, "")
			}
		}
		if a.PendingPermTag != "" && (a.PendingPermTool == "" || a.PendingPermTool == name) {
			target.SetToolPermTag(toolID, internalID, a.PendingPermTag)
			a.PendingPermTag = ""
			a.PendingPermTool = ""
		}
	}
}

func (a *State) handleToolProgress(evt Event, target *transcript.Conversation, effects *Effects) {
	if data, ok := evt.Data.(map[string]any); ok {
		toolID, _ := data["tool_id"].(string)
		internalID, _ := data["internal_id"].(string)
		name, _ := data["name"].(string)
		if name == "" {
			return
		}
		phase, _ := data["phase"].(string)
		message, _ := data["message"].(string)
		path, _ := data["path"].(string)
		linesAdded := toInt(data["lines_added"])
		linesRemoved := toInt(data["lines_removed"])
		estTokens := toInt(data["tool_est_tokens"])

		target.UpdateToolProgress(toolID, internalID, name, phase, message, path, int(linesAdded), int(linesRemoved), int(estTokens))
		if phase == "done" {
			effects.setStatus(toolOperationStatus(name, "done"))
		} else if phase == "error" {
			effects.setStatus(toolOperationStatus(name, "failed"))
		} else if phase != "" && message != "" {
			effects.setStatus(message)
		}
	}
}

func (a *State) handleToolResult(evt Event, target *transcript.Conversation, effects *Effects) {
	if data, ok := evt.Data.(map[string]any); ok {
		toolID, _ := data["tool_id"].(string)
		internalID, _ := data["internal_id"].(string)
		name, _ := data["name"].(string)
		errFlag, _ := data["error"].(string)
		if name == "" || showReply(data, errFlag != "true", target, effects) {
			if interrupted, _ := data["interrupted"].(bool); interrupted && name == "reply" {
				target.InterruptReply(replyCallID(data))
			}
			return
		}
		result, _ := data["result"].(string)
		isError := errFlag == "true"
		outcome, _ := data["outcome"].(toolresult.Outcome)
		identity := target.TurnIdentity()
		if !target.HasToolMessage(toolID, internalID) && result != "" {
			target.AppendMessage(conversation.Message{InternalID: internalID, Role: conversation.RoleTool,
				ToolID: toolID, ToolName: name, Content: SanitizeForTerminal(result), Time: time.Now(),
				TurnGeneration: identity.Generation, AccountID: identity.AccountID,
				ProviderID: identity.ProviderID, ModelID: identity.ModelID})
		}
		estTokens := toInt(data["tool_est_tokens"])
		linesAdded := toInt(data["lines_added"])
		linesRemoved := toInt(data["lines_removed"])
		if isError {
			effects.setStatus(toolOperationStatus(name, "failed"))
		} else {
			effects.setStatus(toolOperationStatus(name, "done"))
		}
		facts := transcript.ToolResult{Failed: isError, Tokens: int(estTokens), LinesAdded: int(linesAdded), LinesRemoved: int(linesRemoved), Outcome: &outcome}
		if duration, present := data["tool_dur_ms"]; present {
			span := time.Duration(toInt(duration)) * time.Millisecond
			facts.Duration = &span
		}
		target.UpdateToolResult(toolID, internalID, result, facts)
		if references, _ := data["references"].([]attachment.Target); len(references) > 0 {
			target.SetToolReferences(toolID, internalID, references)
		}
		if interrupted, _ := data["interrupted"].(bool); interrupted {
			target.MarkToolNotExecuted(toolID, internalID)
			effects.setStatus("Reconnecting before running tool")
		}
	}
}

func toolOperationStatus(name, phase string) string {
	if name == "write_stdin" {
		switch phase {
		case "preparing":
			return "Preparing command"
		case "failed":
			return "Command request failed"
		default:
			return "Command request finished"
		}
	}
	if name == "multi_tool_use.parallel" {
		switch phase {
		case "preparing":
			return "Preparing tools"
		case "failed":
			return "Parallel tools failed"
		default:
			return "Parallel tools finished"
		}
	}
	if phase == "preparing" {
		return "Preparing " + PascalCaseTool(name)
	}
	if phase == "failed" {
		return PascalCaseTool(name) + " failed"
	}
	return PascalCaseTool(name) + " done"
}

func (a *State) handlePermissionResolved(evt Event, target *transcript.Conversation, effects *Effects) {
	data, ok := evt.Data.(map[string]any)
	if !ok {
		return
	}
	toolID, _ := data["tool_id"].(string)
	internalID, _ := data["internal_id"].(string)
	tool, _ := data["tool"].(string)
	decision, _ := data["decision"].(string)
	if decision == "" {
		return
	}
	if !target.SetToolPermTag(toolID, internalID, decision) {
		a.PendingPermTag = decision
		a.PendingPermTool = tool
	}
	switch decision {
	case "denied":
		effects.setStatus("Permission denied for " + PascalCaseTool(tool))
	case "reviewer-denied":
		effects.setStatus("Auto Review blocked " + PascalCaseTool(tool) + ". The agent takes another step.")
	case "reviewer-allowed":
		effects.setStatus("Auto Review allowed " + PascalCaseTool(tool))
	case "always":
		effects.setStatus("Permission always allowed for " + PascalCaseTool(tool))
	default:
		effects.setStatus("Permission allowed for " + PascalCaseTool(tool))
	}
}

func (a *State) handleBlocking(evt Event, target *transcript.Conversation, effects *Effects) {
	var data map[string]string
	questionsJSON := ""
	if d, ok := evt.Data.(map[string]any); ok {
		data = make(map[string]string, len(d))
		for k, v := range d {
			if k == "questions_json" {
				if s, ok := v.(string); ok {
					questionsJSON = s
				}
			}
			data[k] = fmt.Sprintf("%v", v)
		}
	} else if d, ok := evt.Data.(map[string]string); ok {
		data = d
	} else {
		question := fmt.Sprintf("%v", evt.Data)
		data = map[string]string{"question": question}
	}
	question := data["question"]
	operation := data["operation"]
	tool := data["tool"]
	tgt := data["target"]
	risk := data["risk"]
	reason := data["reason"]
	suggestion := data["suggestion"]
	autoReview := data["auto_review"]
	a.PendingBlockID = data["block_id"]
	a.Thinking = false
	effects.Blocking = true
	target.MarkAllThinkingDone()

	if operation == "questions" || operation == "question" {
		effects.Prompt = &Prompt{BlockID: a.PendingBlockID, QuestionsJSON: questionsJSON, IsQuestion: true}
	} else {
		effects.Prompt = &Prompt{BlockID: a.PendingBlockID, Question: question, Operation: operation, Tool: tool, Target: tgt, Risk: risk, Reason: reason, Suggestion: suggestion, AutoReview: autoReview, InvestigationPath: data["plan_investigation_path"] == "true", Directory: data["directory"], Choices: splitChoices(data["choices"]), PersonDecides: data["person_decides"] == "true"}
	}

	a.PendingPermTool = tool
	a.BlockingMsgIdx = -1
}

// handleBlockingAuto handles operations that are auto-allowed because the user
// previously chose "Always Allow". It stores a compact permission tag that will
// be applied to the next matching tool_call message, instead of showing a
// separate verbose message.
func (a *State) handleBlockingAuto(evt Event, target *transcript.Conversation) {
	var data map[string]string
	if d, ok := evt.Data.(map[string]any); ok {
		data = make(map[string]string, len(d))
		for k, v := range d {
			data[k] = fmt.Sprintf("%v", v)
		}
	} else if d, ok := evt.Data.(map[string]string); ok {
		data = d
	} else {
		data = map[string]string{"question": fmt.Sprintf("%v", evt.Data)}
	}
	tool := data["tool"]
	target.MarkAllThinkingDone()
	// Store the tag so it's applied as a muted suffix on the next tool_call.
	a.PendingPermTag = "auto"
	a.PendingPermTool = tool
}

func (a *State) handleDone(evt Event, target *transcript.Conversation, effects *Effects) {
	var content, reason string
	switch d := evt.Data.(type) {
	case string:
		content = d
		if content == "Cancelled." || content == "Cancelled" {
			reason = "cancelled"
		}
	case map[string]any:
		content, _ = d["content"].(string)
		reason, _ = d["reason"].(string)
	}

	if reason == "cancelled" {
		target.MarkAllThinkingInterrupted()
		target.MarkStreamingToolsCancelled()
	} else if reason != "completed" && reason != "" {
		target.MarkAllThinkingInterrupted()
		target.MarkStreamingToolsCancelled()
	} else {
		target.MarkAllThinkingDone()
	}
	a.Thinking = false
	a.Streaming = false
	a.Running = false
	a.Cancelling = false
	a.PendingPermTag = ""
	a.PendingPermTool = ""
	a.PendingBlockID = ""
	a.BlockingMsgIdx = -1
	effects.setThinking(false, false, false)
	effects.setStatus("")

	boundaryID := ""
	if data, ok := evt.Data.(map[string]any); ok {
		boundaryID, _ = data["internal_id"].(string)
	}
	target.Finish(content, reason, boundaryID)

	effects.Done = &DoneResult{AgentID: a.ID, Reason: reason}
}

// FormatErr renders the diagnostic carried by a runtime error event.
func FormatErr(data any) string {
	return fmt.Sprintf("%v", data)
}

func toInt(v any) int {
	switch n := v.(type) {
	case int:
		return n
	case float64:
		return int(n)
	case int64:
		return int(n)
	}
	return 0
}

// splitChoices reads the comma-separated answers of a blocking event.
func splitChoices(value string) []string {
	if value == "" {
		return nil
	}
	return strings.Split(value, ",")
}
