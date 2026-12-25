// Crude: helpers that keep what an import needs whole. They are local to
// Crude's copy of the readers; scripts/agentsview/crude.patch adds them.

package parser

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/tidwall/gjson"

	"go.kenn.io/agentsview/internal/ctxio"
)

// relocatedClaudeToolResult returns the saved output of a Claude tool result
// where it is now. Claude Code records the absolute path of the file when it
// saves it; after the Claude folder moves, such as to another home or to a
// copy, the file is in the session's own tool-results folder under the same
// name.
func relocatedClaudeToolResult(sessionPath, resultPath string) string {
	if claudeToolResultAllowed(sessionPath, resultPath) {
		if _, err := os.Stat(filepath.Clean(resultPath)); err == nil {
			return resultPath
		}
	}
	name := savedOutputName(resultPath)
	if name == "" {
		return resultPath
	}
	for _, dir := range claudeToolResultDirs(sessionPath) {
		candidate := filepath.Join(dir, name)
		if _, err := os.Stat(candidate); err == nil {
			return candidate
		}
	}
	return resultPath
}

// savedOutputName returns the last element of a recorded path, in the
// recording system's path style, or "" when it names no file.
func savedOutputName(recorded string) string {
	recorded = strings.TrimSpace(recorded)
	if i := strings.LastIndexAny(recorded, `/\`); i >= 0 {
		recorded = recorded[i+1:]
	}
	if recorded == "" || recorded == "." || recorded == ".." {
		return ""
	}
	return recorded
}

// readSavedOutput reads a complete tool output that an agent saved apart
// from its session. The output must be inside one of dirs: as recorded, or,
// after the agent's folder moved, under the same name directly in one of
// them. It returns false when no such file is there; the caller keeps the
// text that the session holds and records the gap.
func readSavedOutput(ctx context.Context, recorded string, dirs ...string) (string, bool, error) {
	if err := ctx.Err(); err != nil {
		return "", false, err
	}
	var candidates []string
	if filepath.IsAbs(recorded) {
		candidates = append(candidates, filepath.Clean(recorded))
	}
	if name := savedOutputName(recorded); name != "" {
		for _, dir := range dirs {
			if dir != "" {
				candidates = append(candidates, filepath.Join(dir, name))
			}
		}
	}
	for _, path := range candidates {
		if !savedOutputInside(path, dirs) {
			continue
		}
		text, ok, err := readWholeFile(ctx, path)
		if err != nil || ok {
			return text, ok, err
		}
	}
	return "", false, nil
}

func savedOutputInside(path string, dirs []string) bool {
	for _, dir := range dirs {
		if dir != "" && pathWithinDir(path, filepath.Clean(dir)) {
			return true
		}
	}
	return false
}

// readWholeFile reads a regular file whole. A missing or unreadable file
// returns false and no error; cancellation returns its error.
func readWholeFile(ctx context.Context, path string) (string, bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", false, nil //nolint:nilerr // A missing saved output is a gap, not a failure.
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return "", false, nil //nolint:nilerr // See above.
	}
	var text strings.Builder
	text.Grow(int(info.Size()))
	if _, err := io.Copy(&text, ctxio.Reader{Context: ctx, Reader: f}); err != nil {
		if ctx.Err() != nil {
			return "", false, ctx.Err()
		}
		return "", false, nil
	}
	return text.String(), true, nil
}

// keepRecord adds a source record to a message, unchanged.
func keepRecord(msg *ParsedMessage, records ...string) {
	for _, record := range records {
		if record != "" {
			msg.SourceRecords = append(msg.SourceRecords, strings.Clone(record))
		}
	}
}

// keepRecords adds the same source records to each message that one record
// produced.
func keepRecords(msgs []ParsedMessage, records ...string) {
	for i := range msgs {
		keepRecord(&msgs[i], records...)
	}
}

// piSavedOutput puts the complete output of a Pi tool result in its place.
// Pi keeps the last part of a long output in the session and the whole
// output in a file in the system's temporary folder, which it names in
// details.fullOutputPath. It returns a gap when that file is gone.
func piSavedOutput(ctx context.Context, line string, msg *ParsedMessage) (string, error) {
	recorded := gjson.Get(line, "message.details.fullOutputPath").Str
	if recorded == "" || len(msg.ToolResults) != 1 {
		return "", nil
	}
	result := &msg.ToolResults[0]
	text, ok, err := readSavedOutput(ctx, recorded, os.TempDir())
	if err != nil {
		return "", err
	}
	if !ok {
		return "Pi kept only the last part of the output of tool call " + result.ToolUseID +
			" and its complete output file is gone.", nil
	}
	result.Shown = result.DecodedContent()
	result.ContentText, result.ContentRaw = text, ""
	result.ContentLength = len(text)
	return "", nil
}

// recordKeeper gives each message the source record that produced it, in a
// loop that reads one record at a time and adds zero or more messages for
// it. Call next before each record and done after the loop.
type recordKeeper struct {
	mark   int
	record string
	have   bool
	loose  []looseRecord
}

// looseRecord is a record that added no message. at is the number of
// messages that came before it.
type looseRecord struct {
	at     int
	record string
}

func (k *recordKeeper) next(msgs []ParsedMessage, record string) {
	k.flush(msgs)
	k.mark, k.record, k.have = len(msgs), record, true
}

func (k *recordKeeper) flush(msgs []ParsedMessage) {
	if !k.have {
		return
	}
	k.have = false
	if k.mark > len(msgs) {
		k.mark = len(msgs)
	}
	if k.mark == len(msgs) {
		if k.record != "" {
			k.loose = append(k.loose, looseRecord{at: k.mark, record: strings.Clone(k.record)})
		}
		return
	}
	keepRecords(msgs[k.mark:], k.record)
}

// done keeps the last record and returns the records that added no message.
func (k *recordKeeper) done(msgs []ParsedMessage) []looseRecord {
	k.flush(msgs)
	return k.loose
}

// looseRecordTexts returns the records alone.
func looseRecordTexts(loose []looseRecord) []string {
	out := make([]string, 0, len(loose))
	for _, r := range loose {
		out = append(out, r.record)
	}
	return out
}

// keepLooseClaudeRecords gives a Claude record that the reader skipped,
// such as a hidden reminder, to the message that comes after it, or to the
// last message when none does, so that no record is lost.
func keepLooseClaudeRecords(msgs []ParsedMessage, loose []looseRecord) {
	keepLooseRecords(msgs, loose)
}

// keepLooseRecords gives each record that added no message to the message
// that comes after it, such as the parts of an answer that a later record
// completes, or to the last message when none does.
func keepLooseRecords(msgs []ParsedMessage, loose []looseRecord) {
	if len(msgs) == 0 {
		return
	}
	for _, r := range loose {
		at := min(r.at, len(msgs)-1)
		keepRecord(&msgs[at], r.record)
	}
}

// codexRecords keeps the source records of a Codex rollout and the complete
// outputs of its commands.
type codexRecords struct {
	record string
	used   bool
	loose  []string
	// outputs are the complete outputs of commands by call id. Codex keeps
	// them in the item_completed event of a CommandExecution, and gives
	// the model a shortened output in function_call_output.
	outputs map[string]string
	// provider is the model provider that the rollout names last.
	provider string
}

// begin starts a new source record. A record before it that added nothing
// is kept for the session.
func (r *codexRecords) begin(line string) {
	r.flush()
	r.record, r.used = line, false
}

func (r *codexRecords) flush() {
	if r.record != "" && !r.used {
		r.loose = append(r.loose, strings.Clone(r.record))
	}
	r.record, r.used = "", true
}

// use returns the current record for a message or a result.
func (r *codexRecords) use() string {
	if r.record == "" {
		return ""
	}
	r.used = true
	return strings.Clone(r.record)
}

func (r *codexRecords) done() []string {
	r.flush()
	return r.loose
}

func (r *codexRecords) noteCommandOutput(item gjson.Result) {
	if item.Get("type").Str != "CommandExecution" {
		return
	}
	id := item.Get("id").Str
	output := item.Get("aggregated_output")
	if id == "" || output.Type != gjson.String {
		return
	}
	if r.outputs == nil {
		r.outputs = make(map[string]string)
	}
	r.outputs[strings.Clone(id)] = strings.Clone(output.Str)
}

// commandOutput returns the complete output of a call and, when it differs,
// the output that the model got.
func (r *codexRecords) commandOutput(callID, shown string) (full, givenToModel string) {
	if output, ok := r.outputs[callID]; ok && len(output) > len(shown) {
		return output, shown
	}
	return shown, ""
}

// appendMessage adds a message with its source record.
func (b *codexSessionBuilder) appendMessage(m ParsedMessage) int {
	keepRecord(&m, b.crudeRecords.use())
	if m.Role == RoleAssistant && m.ModelProvider == "" {
		m.ModelProvider = b.crudeRecords.provider
	}
	return b.sink.AppendMessage(m)
}

// geminiDisplay returns the text that Gemini CLI showed the person for a
// tool call, when it is text.
func geminiDisplay(call gjson.Result) string {
	if display := call.Get("resultDisplay"); display.Type == gjson.String {
		return strings.Clone(display.Str)
	}
	return ""
}

const geminiSavedOutputMarker = "For full output see: "

// completeGeminiSession fills what Gemini CLI keeps beside its session file.
// tmp/<project>/.project_root names the project folder. A tool output that
// Gemini CLI shortened names the file with the complete output, which is in
// tmp/<project>/tool-outputs/session-<id>; the person was shown the complete
// text too (resultDisplay). A first message that is Gemini CLI's own
// session context is marked as the agent's own.
func completeGeminiSession(sess *ParsedSession, msgs []ParsedMessage, err error) (*ParsedSession, []ParsedMessage, error) {
	if err != nil || sess == nil {
		return sess, msgs, err
	}
	projectDir := filepath.Dir(filepath.Dir(sess.File.Path))
	if sess.Cwd == "" {
		if data, err := os.ReadFile(filepath.Join(projectDir, ".project_root")); err == nil {
			sess.Cwd = strings.TrimSpace(string(data))
		}
	}
	outputs := filepath.Join(projectDir, "tool-outputs", "session-"+strings.TrimPrefix(sess.ID, "gemini:"))
	for i := range msgs {
		m := &msgs[i]
		if m.Role == RoleUser && strings.HasPrefix(strings.TrimSpace(m.Content), "<session_context>") {
			m.IsSystem = true
		}
		for j := range m.ToolResults {
			result := &m.ToolResults[j]
			display := result.Shown
			result.Shown = ""
			shown := result.DecodedContent()
			full := ""
			if at := strings.Index(shown, geminiSavedOutputMarker); at >= 0 {
				recorded := shown[at+len(geminiSavedOutputMarker):]
				if end := strings.IndexAny(recorded, "\r\n"); end >= 0 {
					recorded = recorded[:end]
				}
				text, ok, readErr := readSavedOutput(context.Background(), strings.TrimSpace(recorded), outputs)
				if readErr != nil {
					return nil, nil, readErr
				}
				switch {
				case ok:
					full = text
				case len(display) > len(shown):
					full = display
				default:
					sess.Gaps = append(sess.Gaps, "Gemini CLI shortened the output of tool call "+result.ToolUseID+
						" and its complete output file is gone.")
				}
			} else if len(display) > len(shown) {
				full = display
			}
			if full != "" {
				result.Shown = shown
				result.ContentText, result.ContentRaw = full, ""
				result.ContentLength = len(full)
			}
		}
	}
	return sess, msgs, nil
}

// openCodeRowRecords returns a message row and its part rows, unchanged.
func openCodeRowRecords(m openCodeMessageRow, parts []openCodePartRow) []string {
	out := make([]string, 0, 1+len(parts))
	out = append(out, m.data)
	for _, p := range parts {
		out = append(out, p.data)
	}
	return out
}

const openCodeSavedOutputMarker = "Full output saved to: "

// keepOpenCodeToolOutput puts the output of an OpenCode tool part, or its
// error, in the call's last result event, and keeps the files that it
// changed.
func keepOpenCodeToolOutput(tc *ParsedToolCall, data string) {
	state := gjson.Get(data, "state")
	output := state.Get("output")
	if output.Type != gjson.String {
		output = state.Get("error")
	}
	if output.Type == gjson.String && output.Str != "" {
		text := strings.Clone(output.Str)
		if n := len(tc.ResultEvents); n > 0 && tc.ResultEvents[n-1].Status != "started" {
			tc.ResultEvents[n-1].Content = text
		} else {
			status := "completed"
			if state.Get("status").Str == "error" {
				status = "errored"
			}
			tc.ResultEvents = append(tc.ResultEvents, ParsedToolResultEvent{
				ToolUseID: tc.ToolUseID, Source: "tool_execution", Status: status, Content: text,
				Timestamp: millisToTime(state.Get("time.end").Int()),
			})
		}
	}
	metadata := state.Get("metadata")
	add := func(m gjson.Result) {
		path := m.Get("filepath").Str
		if path == "" {
			path = m.Get("file").Str
		}
		after := m.Get("after")
		if path == "" || after.Type != gjson.String {
			return
		}
		diff := ParsedDiff{Path: strings.Clone(path), New: strings.Clone(after.Str)}
		if before := m.Get("before"); before.Type == gjson.String {
			old := strings.Clone(before.Str)
			diff.Old = &old
		}
		tc.Diffs = append(tc.Diffs, diff)
	}
	if diff := metadata.Get("filediff"); diff.IsObject() {
		add(diff)
	}
	metadata.Get("files").ForEach(func(_, m gjson.Result) bool {
		if m.IsObject() {
			add(m)
		}
		return true
	})
}

// openCodeDataDir returns OpenCode's data folder for a session's source
// path: the folder of opencode.db, or the folder above storage/.
func openCodeDataDir(sourcePath string) string {
	if before, _, ok := strings.Cut(sourcePath, "#"); ok {
		return filepath.Dir(before)
	}
	dir := filepath.Dir(sourcePath)
	for d := dir; ; {
		if filepath.Base(d) == "storage" {
			return filepath.Dir(d)
		}
		parent := filepath.Dir(d)
		if parent == d {
			return dir
		}
		d = parent
	}
}

// completeOpenCodeOutputs puts the complete output of each tool call that
// OpenCode shortened in its place. OpenCode names the file in tool-output/
// that holds it.
func completeOpenCodeOutputs(ctx context.Context, sess *ParsedSession, msgs []ParsedMessage) error {
	outputs := filepath.Join(openCodeDataDir(sess.File.Path), "tool-output")
	for i := range msgs {
		for j := range msgs[i].ToolCalls {
			call := &msgs[i].ToolCalls[j]
			for k := range call.ResultEvents {
				event := &call.ResultEvents[k]
				at := strings.Index(event.Content, openCodeSavedOutputMarker)
				if at < 0 {
					continue
				}
				recorded := event.Content[at+len(openCodeSavedOutputMarker):]
				if end := strings.IndexAny(recorded, "\r\n"); end >= 0 {
					recorded = recorded[:end]
				}
				text, ok, err := readSavedOutput(ctx, strings.TrimSpace(recorded), outputs)
				if err != nil {
					return err
				}
				if !ok {
					sess.Gaps = append(sess.Gaps, "OpenCode shortened the output of tool call "+call.ToolUseID+
						" and its complete output file is gone.")
					continue
				}
				event.Shown, event.Content = event.Content, text
			}
		}
	}
	return nil
}

// applyKimiReplyModel gives the answers of the turn that just ended the model
// and provider that served them. Kimi Code records only the model's alias
// while the turn runs.
func applyKimiReplyModel(msgs []ParsedMessage, reply gjson.Result) {
	model, provider := reply.Get("model").Str, reply.Get("provider").Str
	if model == "" {
		return
	}
	for i := len(msgs) - 1; i >= 0; i-- {
		m := &msgs[i]
		if m.Role == RoleUser && len(m.ToolResults) == 0 {
			break
		}
		if m.Role == RoleAssistant {
			m.Model, m.ModelProvider = strings.Clone(model), strings.Clone(provider)
		}
	}
}

// kimiTaskID finds the task that holds a command's complete output.
var kimiTaskID = regexp.MustCompile(`(?m)^task_id: (\S+)$`)

// completeKimiSession fills what Kimi Code keeps beside the wire log of an
// agent (sessions/<folder>/<session>/agents/<agent>/wire.jsonl): the
// session's state.json names its folder, and a command whose output is long
// keeps it whole in the agent's tasks/<task>/output.log.
func completeKimiSession(ctx context.Context, wirePath string, sess *ParsedSession, msgs []ParsedMessage) error {
	agentDir := filepath.Dir(wirePath)
	if sess.Cwd == "" {
		state := filepath.Join(filepath.Dir(filepath.Dir(agentDir)), "state.json")
		if data, err := os.ReadFile(state); err == nil {
			sess.Cwd = strings.Clone(gjson.GetBytes(data, "cwd").Str)
		}
	}
	for i := range msgs {
		for j := range msgs[i].ToolResults {
			result := &msgs[i].ToolResults[j]
			shown := result.DecodedContent()
			match := kimiTaskID.FindStringSubmatch(shown)
			if match == nil {
				continue
			}
			tasks := filepath.Join(agentDir, "tasks", match[1])
			text, ok, err := readSavedOutput(ctx, filepath.Join(tasks, "output.log"), tasks)
			if err != nil {
				return err
			}
			if !ok {
				sess.Gaps = append(sess.Gaps, "Kimi Code saved the output of tool call "+result.ToolUseID+
					" as task "+match[1]+", and that file is gone.")
				continue
			}
			result.Shown = shown
			result.ContentText, result.ContentRaw = text, ""
			result.ContentLength = len(text)
		}
	}
	return nil
}

// factoryShortenedOutput is the length at which Droid keeps a long tool
// output in its session file. Droid does not record whether it shortened an
// output, so an output of exactly this length may be part of a longer one.
const factoryShortenedOutput = 32 << 10

// factoryShortenedOutputs says which tool outputs Droid may have kept only
// in part.
func factoryShortenedOutputs(msgs []ParsedMessage) []string {
	var gaps []string
	for _, m := range msgs {
		for _, result := range m.ToolResults {
			if n := len(result.DecodedContent()); n == factoryShortenedOutput {
				gaps = append(gaps, fmt.Sprintf("Droid may have kept only part of the output of tool call %s (%d bytes); its session file does not keep more.",
					result.ToolUseID, n))
			}
		}
	}
	return gaps
}

// completeCursorIDEMessage keeps a Cursor bubble's row and fills the model,
// the thinking and the token use that the bubble records. A bubble with no
// model of its own was answered by the composer's model.
func completeCursorIDEMessage(msg *ParsedMessage, bubble string, composer []byte) {
	keepRecord(msg, bubble)
	if msg.Role != RoleAssistant {
		return
	}
	msg.Model = strings.Clone(gjson.Get(bubble, "modelInfo.modelName").Str)
	if msg.Model == "" {
		msg.Model = strings.Clone(gjson.GetBytes(composer, "modelConfig.modelName").Str)
	}
	if thinking := gjson.Get(bubble, "thinking.text").Str; thinking != "" {
		msg.ThinkingText, msg.HasThinking = strings.Clone(thinking), true
	}
	tokens := gjson.Get(bubble, "tokenCount")
	in, out := tokens.Get("inputTokens"), tokens.Get("outputTokens")
	if in.Exists() || out.Exists() {
		usage := map[string]int64{}
		if in.Exists() {
			usage["input_tokens"] = in.Int()
			msg.ContextTokens, msg.HasContextTokens = int(in.Int()), true
		}
		if out.Exists() {
			usage["output_tokens"] = out.Int()
			msg.OutputTokens, msg.HasOutputTokens = int(out.Int()), true
		}
		if data, err := json.Marshal(usage); err == nil {
			msg.TokenUsage = jsontext.Value(data)
		}
	}
	if gjson.Get(bubble, "toolFormerData.status").Str == "error" {
		for i := range msg.ToolResults {
			msg.ToolResults[i].Status = "errored"
		}
	}
}

// applyFactoryTurnFigures gives a Droid turn's token use to the turn's last
// answer. Droid records it once for the turn, after the turn.
func applyFactoryTurnFigures(msgs []ParsedMessage, figures gjson.Result) {
	if !figures.IsObject() {
		return
	}
	for i := len(msgs) - 1; i >= 0; i-- {
		m := &msgs[i]
		if m.Role == RoleUser && len(m.ToolResults) == 0 {
			return
		}
		if m.Role != RoleAssistant {
			continue
		}
		usage := map[string]int64{}
		for from, to := range map[string]string{
			"inputTokens": "input_tokens", "outputTokens": "output_tokens",
			"cacheReadTokens": "cache_read_input_tokens", "cacheCreationTokens": "cache_creation_input_tokens",
			"thinkingTokens": "reasoning_tokens",
		} {
			if v := figures.Get(from); v.Exists() {
				usage[to] = v.Int()
			}
		}
		if len(usage) == 0 {
			return
		}
		if data, err := json.Marshal(usage, json.Deterministic(true)); err == nil {
			m.TokenUsage = jsontext.Value(data)
		}
		if v, ok := usage["output_tokens"]; ok {
			m.OutputTokens, m.HasOutputTokens = int(v), true
		}
		if v, ok := usage["input_tokens"]; ok {
			m.ContextTokens, m.HasContextTokens = int(v+usage["cache_read_input_tokens"]+usage["cache_creation_input_tokens"]), true
		}
		return
	}
}
