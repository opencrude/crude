package tools

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"crude/agent/docconv"
	"crude/agent/prompt"
	"crude/agent/provider"
	"crude/internal/logger"
	"crude/text/textencoding"
	"crude/text/unidiff"
	"crude/types/attachment"
	"crude/types/toolresult"
	"crude/workspace/fileio"
)

// readFileHint wraps a read_file error. For a missing file it names real
// candidates from the nearest existing directory, so a guessed path costs one
// failed call instead of a list_directory round trip and another guess.
func readFileHint(err error, path string) (result ToolResult) {
	defer func() { result.Outcome = fileFailureOutcome(err) }()
	msg := "Error: " + err.Error()
	if !errors.Is(err, fs.ErrNotExist) || path == "" {
		return ToolResult{Content: msg}
	}
	dir, want := filepath.Dir(path), strings.ToLower(filepath.Base(path))
	for dir != "" && dir != filepath.Dir(dir) {
		if info, statErr := os.Stat(dir); statErr == nil && info.IsDir() {
			break
		}
		want = strings.ToLower(filepath.Base(dir))
		dir = filepath.Dir(dir)
	}
	entries, readErr := os.ReadDir(dir)
	if readErr != nil {
		return ToolResult{Content: msg, AgentHint: prompt.HintDiscoverNames}
	}
	stem := strings.TrimSuffix(want, filepath.Ext(want))
	var close, other []string
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		if entry.IsDir() {
			name += "/"
		}
		lower := strings.ToLower(name)
		if stem != "" && (strings.Contains(lower, stem) || strings.Contains(stem, strings.TrimSuffix(strings.TrimSuffix(lower, "/"), filepath.Ext(lower)))) {
			close = append(close, name)
		} else {
			other = append(other, name)
		}
	}
	candidates := append(close, other...)
	if len(candidates) > 12 {
		candidates = candidates[:12]
	}
	if len(candidates) == 0 {
		return ToolResult{Content: msg, AgentHint: prompt.HintEmptyDirectory(dir)}
	}
	return ToolResult{Content: msg, AgentHint: prompt.HintNearbyEntries(dir, candidates)}
}

// StrArg reads a string argument and falls back to the default when it is missing.
func StrArg(args map[string]any, key string, defaultVal string) string {
	if v, ok := args[key]; ok {
		if s, ok := v.(string); ok {
			return s
		}
		return fmt.Sprintf("%v", v)
	}
	return defaultVal
}

// IntArgAny reads an integer argument from a number or a numeric string.
func IntArgAny(args map[string]any, key string, defaultVal int) int {
	if v, ok := args[key]; ok {
		switch val := v.(type) {
		case float64:
			return int(val)
		case int:
			return val
		case string:
			if val == "" {
				return defaultVal
			}
			n, err := strconv.Atoi(strings.TrimSpace(val))
			if err != nil {
				return defaultVal
			}
			return n
		}
	}
	return defaultVal
}

// BoolArgAny reads a boolean argument from a bool or a recognised string.
func BoolArgAny(args map[string]any, key string, defaultVal bool) bool {
	if v, ok := args[key]; ok {
		switch val := v.(type) {
		case bool:
			return val
		case string:
			switch strings.ToLower(strings.TrimSpace(val)) {
			case "true", "1", "yes":
				return true
			case "false", "0", "no":
				return false
			}
		}
	}
	return defaultVal
}

// FloatArgAny reads a float argument from a number or a numeric string.
func FloatArgAny(args map[string]any, key string, defaultVal float64) float64 {
	if v, ok := args[key]; ok {
		switch val := v.(type) {
		case float64:
			return val
		case int:
			return float64(val)
		case string:
			n, err := strconv.ParseFloat(strings.TrimSpace(val), 64)
			if err != nil {
				return defaultVal
			}
			return n
		}
	}
	return defaultVal
}

type ToolResult struct {
	Content string
	// AgentHint is appended only to provider input, never display evidence.
	AgentHint string
	Outcome   toolresult.Outcome
	// ContentParts is the canonical ordered multimodal result, when supplied.
	// Content remains display/search evidence; encoders never stringify media.
	ContentParts []provider.ContentPart
	Added        int
	Removed      int
	Attachments  []provider.ContentPart
	// References are the retained attachments that Content names by their
	// labels, such as the images a person added to a question answer. The
	// transcript shows each label as an attachment the person can open.
	References []attachment.Target
}

func (r ToolResult) String() string {
	return r.Content
}

// ToolOptions carries per-session capability context for the dispatcher.
type ToolOptions struct {
	// Media describes the active model's media attachment policy for
	// read_file. nil keeps binary reads refused.
	Media *MediaReadPolicy
	// PrepareMutation receives an exact receipt before an Editor mutation.
	PrepareMutation fileio.MutationPrepare
	// WorkDir resolves operands inside freeform patches without rewriting input.
	WorkDir string
}

func mutationPreparer(opts *ToolOptions) fileio.MutationPrepare {
	if opts == nil {
		return nil
	}
	return opts.PrepareMutation
}

func ExecuteWithJSONOptions(tool string, params map[string]any, exec fileio.Executer, ed *fileio.Editor, yolo bool, lg *logger.Logger, ctx context.Context, opts *ToolOptions) ToolResult {
	start := time.Now()
	lg.Debug("DISPATCH", "route", "tool", tool, "has_editor", ed != nil)

	var result ToolResult

	switch tool {
	case "apply_patch":
		result = executeApplyPatch(ctx, params, ed, opts)

	case "read_file":
		path := StrArg(params, "path", "")
		encoded := BoolArgAny(params, "encoded", false)
		offset := IntArgAny(params, "offset", 0)
		limit := IntArgAny(params, "limit", 0)
		lg.Info("TOOL", "call", "tool", tool, "path", path, "encoded", encoded, "offset", offset, "limit", limit)

		// Capability gate: recognised media attachments go through the
		// model's modality policy before generic binary refusal. This is the
		// only place read_file can turn a binary into a context attachment.
		if fi, statErr := os.Lstat(path); statErr == nil && fi.Mode().IsRegular() {
			if handled, mediaResult, attachments := mediaPolicyFor(opts).tryMediaAttachment(path, lg); handled {
				result = ToolResult{Content: mediaResult, Attachments: attachments}
				lg.Info("TOOL", "result", "tool", tool, "path", path, "media", true, "latency_ms", time.Since(start).Milliseconds())
				break
			}
		}
		if fi, err := os.Stat(path); err == nil && fi.IsDir() {
			entries, err := exec.ListDir(path)
			if err != nil {
				result = ToolResult{Content: "Error: " + err.Error()}
				lg.Warn("TOOL", "error", "tool", tool, "error", err.Error())
				break
			}
			if len(entries) == 0 {
				result = ToolResult{Content: fmt.Sprintf("Directory %s is empty (no files or subdirectories). This is a successful result, not an error — the directory exists but contains nothing.", path)}
			} else {
				result = ToolResult{Content: formatDirEntries(path, entries)}
			}
			lg.Info("TOOL", "result", "tool", tool, "path", path, "redirected", "list_directory", "latency_ms", time.Since(start).Milliseconds())
			break
		}
		if docconv.SupportedExt(strings.ToLower(filepath.Ext(path))) {
			content, _ := tryDocRead(path, offset, limit, lg)
			result = ToolResult{Content: content}
			break
		}
		reader := ed
		if reader == nil {
			reader = fileio.NewEditor("", lg)
		}
		content, encoding, err := reader.ReadText(path)
		if err != nil {
			result = readFileHint(err, path)
			break
		}
		if encoded {
			content = fileio.EncodeHashlines(content)
		}
		result = ToolResult{Content: formatReadFile(path, content, offset, limit)}
		if encoding != textencoding.UTF8 {
			result.Content = "Encoding: " + encoding.Label() + "\n" + result.Content
		}

		lg.Info("TOOL", "result", "tool", tool, "path", path, "latency_ms", time.Since(start).Milliseconds())

	case "write_file":
		content := StrArg(params, "content", "")
		path := StrArg(params, "path", "")
		lg.Info("TOOL", "call", "tool", tool, "path", path, "content_len", len(content))
		if content != "" && len([]rune(content)) > 200 {
			lg.Debug("DISPATCH", "content_preview", "first_80", string([]rune(content)[:80])+"…")
		}
		writer := ed
		if writer == nil {
			if mutationPreparer(opts) != nil {
				result = ToolResult{Content: "Error: mutation receipt requires an editor"}
				break
			}
			writer = fileio.NewEditor("", lg)
		}
		oldContent, encoding, readErr := writer.ReadText(path)
		if readErr != nil && !errors.Is(readErr, fs.ErrNotExist) {
			result = readFileHint(readErr, path)
			break
		}
		if err := writer.WriteTracked(path, content, mutationPreparer(opts)); err != nil {
			result = ToolResult{Content: "Error: " + err.Error()}
			break
		}
		result = formatWriteResult(path, strings.Count(content, "\n")+1, oldContent, content)
		if encoding != textencoding.UTF8 {
			result.Content += "\nEncoding: " + encoding.Label() + " (preserved)"
		}

		lg.Info("TOOL", "result", "tool", tool, "path", path, "latency_ms", time.Since(start).Milliseconds())

	case "edit_file":
		path := StrArg(params, "path", "")
		oldString := StrArg(params, "old_string", "")
		newString := StrArg(params, "new_string", "")
		if oldString == newString {
			result = noChangeEditResult(oldString, newString)
			break
		}
		lg.Info("TOOL", "call", "tool", tool, "path", path, "old_len", len(oldString), "new_len", len(newString))
		if len([]rune(oldString)) > 80 {
			lg.Debug("DISPATCH", "old_preview", "first_80", string([]rune(oldString)[:80])+"…")
		}
		writer := ed
		if writer == nil {
			if mutationPreparer(opts) != nil {
				result = ToolResult{Content: "Error: mutation receipt requires an editor"}
				break
			}
			writer = fileio.NewEditor("", lg)
		}
		orig, encoding, err := writer.ReadText(path)
		if err != nil {
			result = readFileHint(err, path)
			break
		}
		if err := writer.PatchTracked(path, []fileio.SearchReplace{{Search: oldString, Replace: newString}}, mutationPreparer(opts)); err != nil {
			result = ToolResult{Content: fmt.Sprintf("Error: %v", err), AgentHint: prompt.HintVerifyEditContent, Outcome: fileFailureOutcome(err)}
			break
		}
		// Render text, never the encoded byte image, in the result's diff.
		replaced, _, err := writer.ReadText(path)
		if err != nil {
			result = ToolResult{Content: "File changed, but its new contents could not be read: " + err.Error()}
			break
		}
		if replaced == orig {
			result = noChangeEditResult(oldString, newString)
			break
		}
		result = formatEditResult(path, 1, orig, replaced)
		if encoding != textencoding.UTF8 {
			result.Content += "\nEncoding: " + encoding.Label() + " (preserved)"
		}

		lg.Info("TOOL", "result", "tool", tool, "path", path, "latency_ms", time.Since(start).Milliseconds())

	case "delete_file":
		path := StrArg(params, "path", "")
		lg.Info("TOOL", "call", "tool", tool, "path", path)
		if ed != nil {
			if err := ed.DeleteTracked(path, mutationPreparer(opts)); err != nil {
				result = ToolResult{Content: "Error: " + err.Error()}
				lg.Warn("TOOL", "error", "tool", tool, "error", err.Error())
				break
			}
			result = ToolResult{Content: "Deleted: " + path}
		} else {
			if mutationPreparer(opts) != nil {
				result = ToolResult{Content: "Error: mutation receipt requires an editor"}
				break
			}
			unlock := fileio.LockTreeMutation()
			err := os.Remove(path)
			unlock()
			if err != nil {
				result = ToolResult{Content: "Error: " + err.Error()}
				lg.Warn("TOOL", "error", "tool", tool, "error", err.Error())
				break
			}
			result = ToolResult{Content: "Deleted: " + path}
		}
		lg.Info("TOOL", "result", "tool", tool, "path", path, "latency_ms", time.Since(start).Milliseconds())

	case "move_file":
		source := StrArg(params, "source", "")
		dest := StrArg(params, "destination", "")
		lg.Info("TOOL", "call", "tool", tool, "source", source, "destination", dest)
		if ed != nil {
			if err := ed.MoveTracked(source, dest, mutationPreparer(opts)); err != nil {
				result = ToolResult{Content: "Error: " + err.Error()}
				lg.Warn("TOOL", "error", "tool", tool, "error", err.Error())
				break
			}
			result = ToolResult{Content: fmt.Sprintf("Moved %s → %s", source, dest)}
		} else {
			if mutationPreparer(opts) != nil {
				result = ToolResult{Content: "Error: mutation receipt requires an editor"}
				break
			}
			unlock := fileio.LockTreeMutation()
			if err := os.MkdirAll(filepath.Dir(dest), 0755); err != nil {
				unlock()
				result = ToolResult{Content: "Error: " + err.Error()}
				lg.Warn("TOOL", "error", "tool", tool, "error", err.Error())
				break
			}
			if err := os.Rename(source, dest); err != nil {
				unlock()
				result = ToolResult{Content: "Error: " + err.Error()}
				lg.Warn("TOOL", "error", "tool", tool, "error", err.Error())
				break
			}
			unlock()
			result = ToolResult{Content: fmt.Sprintf("Moved %s → %s", source, dest)}
		}
		lg.Info("TOOL", "result", "tool", tool, "source", source, "destination", dest, "latency_ms", time.Since(start).Milliseconds())

	case "copy_file":
		source := StrArg(params, "source", "")
		dest := StrArg(params, "destination", "")
		lg.Info("TOOL", "call", "tool", tool, "source", source, "destination", dest)
		if ed != nil {
			if err := ed.CopyTracked(source, dest, mutationPreparer(opts)); err != nil {
				result = ToolResult{Content: "Error: " + err.Error()}
				lg.Warn("TOOL", "error", "tool", tool, "error", err.Error())
				break
			}
			result = ToolResult{Content: fmt.Sprintf("Copied %s → %s", source, dest)}
		} else {
			if mutationPreparer(opts) != nil {
				result = ToolResult{Content: "Error: mutation receipt requires an editor"}
				break
			}
			unlock := fileio.LockTreeMutation()
			in, err := os.Open(source)
			if err != nil {
				unlock()
				result = ToolResult{Content: "Error: " + err.Error()}
				lg.Warn("TOOL", "error", "tool", tool, "error", err.Error())
				break
			}
			defer in.Close()
			if err := os.MkdirAll(filepath.Dir(dest), 0755); err != nil {
				unlock()
				result = ToolResult{Content: "Error: " + err.Error()}
				lg.Warn("TOOL", "error", "tool", tool, "error", err.Error())
				break
			}
			out, err := os.Create(dest)
			if err != nil {
				unlock()
				result = ToolResult{Content: "Error: " + err.Error()}
				lg.Warn("TOOL", "error", "tool", tool, "error", err.Error())
				break
			}
			defer out.Close()
			if _, err := io.Copy(out, in); err != nil {
				unlock()
				result = ToolResult{Content: "Error: " + err.Error()}
				lg.Warn("TOOL", "error", "tool", tool, "error", err.Error())
				break
			}
			unlock()
			result = ToolResult{Content: fmt.Sprintf("Copied %s → %s", source, dest)}
		}
		lg.Info("TOOL", "result", "tool", tool, "source", source, "destination", dest, "latency_ms", time.Since(start).Milliseconds())

	case "list_directory":
		path := StrArg(params, "path", "")
		recursive := BoolArgAny(params, "recursive", false)
		lg.Info("TOOL", "call", "tool", tool, "path", path, "recursive", recursive)
		if recursive {
			result = ToolResult{Content: listDirectoryRecursive(path, exec)}
		} else {
			entries, err := exec.ListDir(path)
			if err != nil {
				result = ToolResult{Content: "Error: " + err.Error()}
				lg.Warn("TOOL", "error", "tool", tool, "error", err.Error())
				break
			}
			if len(entries) == 0 {
				result = ToolResult{Content: fmt.Sprintf("Directory %s is empty (no files or subdirectories). This is a successful result, not an error — the directory exists but contains nothing.", path)}
			} else {
				result = ToolResult{Content: formatDirEntries(path, entries)}
			}
		}
		lg.Info("TOOL", "result", "tool", tool, "path", path, "latency_ms", time.Since(start).Milliseconds())

	case "glob_files":
		pattern := StrArg(params, "pattern", "")
		baseDir := StrArg(params, "base_dir", ".")
		includeHidden := BoolArgAny(params, "include_hidden", false)
		lg.Info("TOOL", "call", "tool", tool, "pattern", pattern, "base_dir", baseDir, "include_hidden", includeHidden)
		matches, err := exec.GlobFiles(baseDir, pattern, includeHidden)
		if err != nil {
			result = ToolResult{Content: "Error: " + err.Error()}
			lg.Warn("TOOL", "error", "tool", tool, "error", err.Error())
			break
		}
		if len(matches) == 0 {
			result = ToolResult{Content: fmt.Sprintf("No files matching %q under %s", pattern, displayPath(StrArg(params, "_display_root", ""), baseDir))}
		} else {
			displayRoot := StrArg(params, "_display_root", "")
			var sb strings.Builder
			fmt.Fprintf(&sb, "%d file(s) matching %q under %s:\n", len(matches), pattern, displayPath(displayRoot, baseDir))
			for _, m := range matches {
				sb.WriteString(displayPath(displayRoot, m))
				sb.WriteByte('\n')
			}
			result = ToolResult{Content: strings.TrimRight(sb.String(), "\n")}
		}
		lg.Info("TOOL", "result", "tool", tool, "matches", len(matches), "latency_ms", time.Since(start).Milliseconds())

	case "grep_files":
		pattern := StrArg(params, "pattern", "")
		searchPath := StrArg(params, "path", ".")
		recursive := BoolArgAny(params, "recursive", true)
		includeHidden := BoolArgAny(params, "include_hidden", false)
		lg.Info("TOOL", "call", "tool", tool, "pattern", pattern, "path", searchPath, "recursive", recursive, "include_hidden", includeHidden)
		matches, err := exec.GrepFiles(pattern, searchPath, recursive, includeHidden)
		if err != nil {
			result = ToolResult{Content: "Error: " + err.Error()}
			lg.Warn("TOOL", "error", "tool", tool, "error", err.Error())
			break
		}
		if len(matches) == 0 {
			result = ToolResult{Content: fmt.Sprintf("No matches for %q in %s", pattern, displayPath(StrArg(params, "_display_root", ""), searchPath))}
		} else {
			displayRoot := StrArg(params, "_display_root", "")
			var sb strings.Builder
			fmt.Fprintf(&sb, "%d match(es) for %q in %s:\n", len(matches), pattern, displayPath(displayRoot, searchPath))
			if len(matches) >= fileio.MaxGrepResults {
				fmt.Fprintf(&sb, "(stopped at %d matches; narrow the pattern or path)\n", fileio.MaxGrepResults)
			}
			for _, m := range matches {
				fmt.Fprintf(&sb, "%s:%d: %s\n", displayPath(displayRoot, m.Path), m.LineNum, m.Line)
			}
			result = ToolResult{Content: strings.TrimRight(sb.String(), "\n")}
		}
		lg.Info("TOOL", "result", "tool", tool, "matches", len(matches), "latency_ms", time.Since(start).Milliseconds())

	case "reply":
		content := StrArg(params, "content", "")
		lg.Info("TOOL", "call", "tool", tool, "content_len", len(content))
		result = ToolResult{Content: content}
		lg.Info("TOOL", "result", "tool", tool, "content_len", len(content), "latency_ms", time.Since(start).Milliseconds())

	default:
		lg.Error("TOOL", "unknown_tool", "tool", tool)
		result = ToolResult{Content: "Error: unknown tool: " + tool}
	}

	return result
}

func fileFailureOutcome(err error) toolresult.Outcome {
	for cause := errors.Unwrap(err); cause != nil; cause = errors.Unwrap(err) {
		err = cause
	}
	return toolresult.Outcome{State: toolresult.Failed, Summary: ResultReason(err.Error())}
}

// tryDocRead attempts to convert a binary document file to Markdown
// and format it for display (with offset/limit support, line-based).
// Returns the formatted content and true if the conversion succeeded,
// or ("", false) if the format is not supported or conversion failed.
func tryDocRead(path string, offset, limit int, lg *logger.Logger) (string, bool) {
	ext := strings.ToLower(filepath.Ext(path))
	if !docconv.SupportedExt(ext) {
		return "", false
	}

	formatName := docconv.FormatName(ext)
	lg.Info("DOCONV", "converting", "path", path, "format", formatName)
	md, meta, err := docconv.ConvertFile(path)
	if err != nil {
		lg.Warn("DOCONV", "conversion_failed", "path", path, "error", err.Error())
		return fmt.Sprintf("Error: %s file detected but conversion failed: %s — the file may be corrupted or image-only", formatName, err.Error()), false
	}

	// Build full output: header line + blank line + markdown content
	var sb strings.Builder
	sb.WriteString(docconv.Header(path, meta))
	sb.WriteString(md)
	full := sb.String()

	// Apply line-based offset/limit (same model as formatReadFile)
	lines := strings.Split(full, "\n")
	total := len(lines)

	startIdx := 0
	if offset > 1 {
		startIdx = offset - 1
	}
	if startIdx >= total {
		if total == 0 {
			return "", false
		}
		startIdx = total - 1
	}

	endIdx := total
	if limit > 0 && startIdx+limit < total {
		endIdx = startIdx + limit
	}

	slice := lines[startIdx:endIdx]
	var out strings.Builder
	if offset > 1 || limit > 0 {
		fmt.Fprintf(&out, "Lines %d–%d of converted document (%d total)\n\n", startIdx+1, endIdx, total)
	}
	out.WriteString(strings.Join(slice, "\n"))
	return strings.TrimRight(out.String(), "\n"), true
}

func formatWriteResult(path string, lines int, oldContent, newContent string) ToolResult {
	var sb strings.Builder
	fmt.Fprintf(&sb, "Written %d lines to %s\n", lines, path)
	diffText, additions, removals := unidiff.GenerateDiff(oldContent, newContent, path)
	diffText = strings.TrimSpace(diffText)
	if !unidiff.IsEmptyDiff(diffText) {
		sb.WriteString("\n```diff\n")
		sb.WriteString(diffText)
		sb.WriteString("\n```\n")
	}
	return ToolResult{Content: sb.String(), Added: additions, Removed: removals}
}

func formatEditResult(path string, count int, oldContent, newContent string) ToolResult {
	var sb strings.Builder
	if count == 1 {
		fmt.Fprintf(&sb, "Replaced 1 occurrence in %s\n", path)
	} else {
		fmt.Fprintf(&sb, "Replaced %d occurrences in %s\n", count, path)
	}
	diffText, additions, removals := unidiff.GenerateDiff(oldContent, newContent, path)
	diffText = strings.TrimSpace(diffText)
	if !unidiff.IsEmptyDiff(diffText) {
		sb.WriteString("\n```diff\n")
		sb.WriteString(diffText)
		sb.WriteString("\n```\n")
	}
	return ToolResult{Content: sb.String(), Added: additions, Removed: removals}
}

// noChangeEditResult reports a patch that would leave the file byte-identical as
// a failure rather than a success. Crude always recovers a match (exact,
// whitespace-normalised, then re-indented), so a patch can resolve to the text
// the file already holds: the edit did not happen, and reporting "Replaced 1
// occurrence" would both mislead the model and hand the projection a body that
// is prose instead of a patch. A no-change edit is an error the model must
// correct; Claude Code's Edit tool uses the same contract ("No changes to
// make: old_string and new_string are exactly the same.").
func noChangeEditResult(oldString, newString string) ToolResult {
	reason := "no changes to make: the patch left the file byte-identical"
	if oldString == newString {
		reason = "no changes to make: old_string and new_string are exactly the same"
	}
	return ToolResult{Content: "Error: " + reason, AgentHint: prompt.HintNoChangeEdit}
}

// displayPath renders path relative to root when it lies inside it, so search
// results cost fewer tokens and can be passed straight back to file tools,
// which resolve relative paths against the same workspace root.
func displayPath(root, path string) string {
	if root == "" || path == "" {
		return path
	}
	rel, err := filepath.Rel(root, filepath.FromSlash(path))
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return path
	}
	if rel == "." {
		return "."
	}
	return filepath.ToSlash(rel)
}
