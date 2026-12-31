package turnloop

import (
	"encoding/json"
	"path/filepath"
	"regexp"
	"strings"

	"crude/agent/tools"
)

// agentToolName matches a title that starts with the name of a tool, as in
// "read_files: {…}", "shell · cat data.txt" or only "Bash".
var agentToolName = regexp.MustCompile(`^([A-Za-z][A-Za-z0-9_-]*)(?:\s*(?::|·)\s*(.*))?$`)

// agentCall is a tool call of an agent program in Crude's words.
type agentCall struct {
	kind string
	// title says what the call works on. It holds no JSON.
	title   string
	command string
	paths   []string
}

func (t *externalTool) describe() agentCall {
	return describeAgentCall(ExternalToolCall{Kind: t.kind, Name: t.name, Title: t.title, Input: t.input, Paths: t.paths})
}

// describeAgentCall reads what an agent reported about a tool call. Agent
// programs report the same action in different ways: some give a kind, a
// title for people and the files, others only the name of the tool and its raw
// input. The person sees one form for all of them.
func describeAgentCall(report ExternalToolCall) agentCall {
	kind, input := report.Kind, report.Input
	call := agentCall{kind: kind, title: strings.TrimSpace(report.Title), paths: report.Paths}
	name, operand := report.Name, ""
	if at := strings.IndexAny(call.title, "{["); at >= 0 && rawInputText(call.title[at:], input) {
		call.title = strings.TrimRight(call.title[:at], " :·(")
	}
	if match := agentToolName.FindStringSubmatch(call.title); match != nil && (name == "" || strings.EqualFold(match[1], name)) {
		name, operand = match[1], strings.TrimSpace(match[2])
	}
	onlyName := call.title == "" || strings.EqualFold(call.title, name)
	if kind == "" || kind == "other" {
		// The name of a tool from a tool server says nothing about its kind.
		if named := tools.ExternalToolKind(name); name != "" && !strings.HasPrefix(name, "mcp") && named != "think" {
			call.kind = named
		}
	}
	switch call.kind {
	case "execute":
		// The place of a command is its folder, not what it works on.
		call.command, call.paths = externalCommandLine(input), nil
	case "read", "edit", "delete", "move":
		if len(call.paths) == 0 {
			call.paths = inputPaths(input)
		}
	}
	switch {
	case operand != "" && call.kind != kind:
		// The name of the tool is now the kind.
		call.title = operand
	case onlyName && len(input) > 0:
		if summary := tools.SummarizeArgs(name, string(input)); summary != "" {
			call.title = summary
		}
	}
	if call.title == "" {
		call.title = name
	}
	if strings.EqualFold(call.title, name) && call.kind != "other" && tools.ExternalToolKind(name) == call.kind && name != strings.ToUpper(name) {
		// "Reading" says all that "read" or "ReadFile" says.
		call.title = ""
	}
	return call
}

// rawInputText reports whether text is the raw input of a call, complete or
// cut, and not words for the person that hold a bracket.
func rawInputText(text string, input json.RawMessage) bool {
	if json.Valid([]byte(text)) {
		return true
	}
	compact := func(s string) string {
		return strings.Map(func(r rune) rune {
			if r == ' ' || r == '\n' || r == '\t' || r == '\r' {
				return -1
			}
			return r
		}, s)
	}
	text = compact(strings.TrimRight(strings.TrimSpace(text), ".…"))
	return strings.HasPrefix(text, `{"`) || len(text) > 1 && strings.HasPrefix(compact(string(input)), text)
}

// inputPaths finds the files in the raw input of a file tool.
func inputPaths(input json.RawMessage) []string {
	var fields map[string]json.RawMessage
	if json.Unmarshal(input, &fields) != nil {
		return nil
	}
	var paths []string
	add := func(raw json.RawMessage) {
		var path string
		if json.Unmarshal(raw, &path) == nil && strings.TrimSpace(path) != "" {
			paths = append(paths, path)
		}
	}
	names := []string{"path", "file_path", "filePath", "filepath", "absolute_path", "notebook_path", "file"}
	for _, name := range names {
		if add(fields[name]); len(paths) > 0 {
			return paths
		}
	}
	for _, name := range []string{"files", "paths", "file_paths"} {
		var items []json.RawMessage
		if json.Unmarshal(fields[name], &items) != nil {
			continue
		}
		for _, item := range items {
			var file map[string]json.RawMessage
			if json.Unmarshal(item, &file) != nil {
				add(item)
				continue
			}
			for _, field := range names {
				before := len(paths)
				if add(file[field]); len(paths) > before {
					break
				}
			}
		}
	}
	if len(paths) == 0 {
		for _, name := range []string{"input", "patch", "patchText"} {
			var patch string
			if json.Unmarshal(fields[name], &patch) != nil || patch == "" {
				continue
			}
			arguments, _ := json.Marshal(map[string]string{"input": patch})
			paths, _ = tools.FileOperands("apply_patch", string(arguments))
			break
		}
	}
	return paths
}

// absolutePaths names files the same way for every agent, so that an "always"
// answer and Local History mean the same file.
func (t *ExternalTurn) absolutePaths(paths []string) []string {
	if t.Agent == nil || t.Agent.WorkDir == "" {
		return paths
	}
	out := make([]string, len(paths))
	for i, path := range paths {
		if out[i] = path; !filepath.IsAbs(path) {
			out[i] = filepath.Join(t.Agent.WorkDir, path)
		}
	}
	return out
}

// projectPaths names the files of the work folder without the folder, as
// Crude's own agents do. Most agent programs report full paths.
func (t *ExternalTurn) projectPaths(paths []string) []string {
	if t.Agent == nil || t.Agent.WorkDir == "" {
		return paths
	}
	out := make([]string, len(paths))
	for i, path := range paths {
		out[i] = path
		if !filepath.IsAbs(path) {
			continue
		}
		if relative, err := filepath.Rel(t.Agent.WorkDir, path); err == nil && relative != "." && filepath.IsLocal(relative) {
			out[i] = relative
		}
	}
	return out
}
