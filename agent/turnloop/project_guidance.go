package turnloop

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"crude/agent/codexio"
	rootprompt "crude/agent/prompt"
	"crude/agent/provider"
	"crude/workspace/fileio"
)

const guidanceVerificationPasses = 3

type projectGuidance struct {
	set           *rootprompt.GuidanceSet
	rendered      string
	digest        string
	basePrompt    string
	initialPrompt string
	// supersedes is the epoch prompt a checkpoint replaced; requests built
	// from it receive the checkpoint's prompt.
	supersedes string
	snapshot   *GuidanceEpoch
	warned     bool
}

// GuidanceEpoch is the project guidance that one context generation started
// with. Codex and Claude Code load project instructions when a context starts
// or is compacted and send later changes as appended messages, because any
// change to the system prompt makes the provider re-read the whole history
// without cache. Only the delivered projections and source identities are
// saved. Source files are still read completely on every new attempt.
type GuidanceEpoch struct {
	BaseHash [32]byte
	Root     string
	Scopes   []string
	Initial  string
	Rendered string
	Digest   string
}

// checkpointEpoch is the guidance a checkpoint is made with and starts its
// context with: the current complete guidance, including guidance admitted as
// messages that the checkpoint replaces.
func (g *projectGuidance) checkpointEpoch() *projectGuidance {
	if g == nil {
		return nil
	}
	next := *g
	next.initialPrompt, next.supersedes = g.basePrompt+"\n\n"+g.rendered, g.initialPrompt
	return &next
}

// GuidanceSnapshot returns the guidance epoch this agent ended with, or nil
// when it read no project guidance.
func (a *Agent) GuidanceSnapshot() *GuidanceEpoch {
	return a.guidance.epoch(a.WorkDir)
}

func (g *projectGuidance) epoch(root string) *GuidanceEpoch {
	if g == nil || g.set == nil {
		return nil
	}
	initial := g.initialPrompt[len(g.basePrompt)+2:]
	if s := g.snapshot; s != nil && s.Root == root && s.Digest == g.digest &&
		s.Initial == initial && s.Rendered == g.rendered && len(s.Scopes) == g.set.ScopeCount() && g.set.CoversScopes(s.Scopes) {
		return s
	}
	g.snapshot = &GuidanceEpoch{
		BaseHash: sha256.Sum256([]byte(g.basePrompt)), Root: root, Scopes: g.set.Scopes(),
		Initial: initial, Rendered: g.rendered, Digest: g.digest,
	}
	return g.snapshot
}

func (a *Agent) loadProjectGuidance(ctx context.Context, systemPrompt string) (string, error) {
	if a.WorkDir == "" {
		return systemPrompt, nil
	}
	epoch := a.GuidanceEpoch
	if g := a.guidance; g != nil {
		if systemPrompt == g.initialPrompt || (g.supersedes != "" && systemPrompt == g.supersedes) {
			systemPrompt = g.basePrompt
		}
		epoch = a.GuidanceSnapshot()
	}
	var scopes []string
	if epoch != nil && epoch.Root == a.WorkDir {
		scopes = epoch.Scopes
	}
	set, err := rootprompt.ReadGuidanceScopes(ctx, a.WorkDir, a.AsyncMgr.TempDir(), a.GuidancePaths, scopes)
	if err != nil {
		return "", err
	}
	digest := set.Digest()
	// A saved prompt may include instructions from a former external or
	// scratch directory. Filtering just the paths would still resend its text.
	if epoch != nil && epoch.Root == a.WorkDir && set.CoversScopes(scopes) && epoch.BaseHash == sha256.Sum256([]byte(systemPrompt)) {
		g := &projectGuidance{set: set, digest: epoch.Digest, basePrompt: systemPrompt,
			initialPrompt: systemPrompt + "\n\n" + epoch.Initial, rendered: epoch.Rendered, snapshot: epoch}
		if digest != g.digest {
			rendered, err := a.renderProjectGuidance(ctx, set, systemPrompt)
			if err != nil {
				return "", err
			}
			g.rendered, g.digest = rendered, digest
			a.pendingGuidanceUpdate = rendered
		}
		a.guidance = g
		return g.initialPrompt, nil
	}
	guidance := &projectGuidance{set: set, digest: digest, basePrompt: systemPrompt}
	guidance.rendered, err = a.renderProjectGuidance(ctx, set, systemPrompt)
	if err != nil {
		return "", err
	}
	systemPrompt += "\n\n" + guidance.rendered
	guidance.initialPrompt = systemPrompt
	a.guidance = guidance
	return systemPrompt, nil
}

func (a *Agent) guidanceTokenBudget(systemPrompt string) (int, error) {
	window := 128_000
	if a.Provider != nil {
		window = a.Provider.ContextWindow(a.Model)
	}
	if window <= 0 {
		window = 128_000
	}
	available := window - provider.EstimateTokens(systemPrompt, a.Model) - a.outputTokenLimit(window, 0) - contextSafetyReserve(window)
	if available < 2048 {
		return 0, errors.New("model context has insufficient room for project guidance and a normal response")
	}
	budget := min(65_536, max(4096, window/8))
	budget = min(budget, available/2)
	if budget < 1024 {
		return 0, errors.New("model context has insufficient room for a bounded project-guidance ledger")
	}
	return budget, nil
}

func (a *Agent) renderProjectGuidance(ctx context.Context, set *rootprompt.GuidanceSet, systemPrompt string) (string, error) {
	if len(set.Documents()) == 0 {
		return set.Verbatim(), nil
	}
	budget, err := a.guidanceTokenBudget(systemPrompt)
	if err != nil {
		return "", err
	}
	verbatim := set.Verbatim()
	if provider.EstimateTokens(verbatim, a.Model) <= budget {
		return verbatim, nil
	}
	compilerProvider := a.CompactionProvider
	if compilerProvider == nil {
		compilerProvider = a.Provider
	}
	compilerIdentity := "unavailable"
	if compilerProvider != nil {
		compilerIdentity = strings.Join([]string{compilerProvider.ID, compilerProvider.AccountID, compilerProvider.ProtocolID(), compilerProvider.BaseURL, compilerProvider.Model}, "|")
	}
	cacheKey := set.Digest() + fmt.Sprintf(":v%s:target=%s:budget=%d:compiler=%s", rootprompt.GuidanceCompilerVersion, a.Model, budget, compilerIdentity)
	if a.GuidanceCacheLoad != nil {
		if cached, ok := a.GuidanceCacheLoad(cacheKey); ok {
			return cached, nil
		}
	}
	ledger, err := a.compileProjectGuidance(ctx, set, budget)
	if err != nil {
		return "", err
	}
	if a.GuidanceCacheStore != nil {
		a.GuidanceCacheStore(cacheKey, ledger)
	}
	return ledger, nil
}

type guidanceChunk struct {
	Path      string                  `json:"path"`
	Scope     string                  `json:"scope"`
	Kind      rootprompt.GuidanceKind `json:"kind"`
	SHA256    string                  `json:"sha256"`
	StartByte int                     `json:"start_byte"`
	EndByte   int                     `json:"end_byte"`
	FileBytes int                     `json:"file_bytes"`
	Content   string                  `json:"content"`
}

func (a *Agent) compileProjectGuidance(ctx context.Context, set *rootprompt.GuidanceSet, targetLedgerBudget int) (string, error) {
	compilerProvider := a.CompactionProvider
	compilerModel := ""
	maxOutput := a.CompactionMaxOutput
	if compilerProvider == nil {
		compilerProvider = a.Provider
	}
	if compilerProvider == nil {
		return "", errors.New("project guidance requires a configured provider")
	}
	compilerModel = compilerProvider.Model
	if compilerModel == "" {
		compilerModel = a.Model
	}
	window := compilerProvider.ContextWindow(compilerModel)
	if window <= 0 {
		window = 128_000
	}
	ledgerBudget := min(targetLedgerBudget, max(1024, window/4))
	if maxOutput <= 0 {
		maxOutput = min(maxOutputTokensForContext(window), max(4096, ledgerBudget*2), max(1024, window/3))
	} else {
		maxOutput = min(maxOutput, max(1024, window/3))
	}
	if maxOutput < ledgerBudget {
		ledgerBudget = maxOutput
	}
	if ledgerBudget < 1024 {
		return "", fmt.Errorf("guidance compiler output capacity %d cannot hold a useful complete ledger", maxOutput)
	}
	fixed := provider.EstimateTokens(rootprompt.GuidanceCompilerSystem(), compilerModel) + ledgerBudget + maxOutput + contextSafetyReserve(window) + 512
	chunkTokens := min(32_768, window-fixed)
	if chunkTokens < 1024 {
		return "", fmt.Errorf("guidance compiler context %d cannot preserve a %d-token ledger and process a complete chunk", window, ledgerBudget)
	}
	chunkBytes := chunkTokens * 3
	ledger := rootprompt.InitialGuidanceLedger()
	processed := 0
	var chunks []guidanceChunk
	for _, document := range set.Documents() {
		for start := 0; start < len(document.Content); {
			if err := ctx.Err(); err != nil {
				return "", err
			}
			end := min(len(document.Content), start+chunkBytes)
			for end < len(document.Content) && !utf8.RuneStart(document.Content[end]) {
				end--
			}
			if end <= start {
				return "", fmt.Errorf("cannot split UTF-8 guidance %s at byte %d", document.Path, start)
			}
			chunk := guidanceChunk{Path: document.Path, Scope: document.Scope, Kind: document.Kind,
				SHA256: document.SHA256, StartByte: start, EndByte: end, FileBytes: document.Bytes, Content: document.Content[start:end]}
			chunks = append(chunks, chunk)
			payload, err := json.Marshal(chunk)
			if err != nil {
				return "", err
			}
			user := rootprompt.GuidanceCompilationRequest(ledger, payload)
			result, err := a.requestGuidanceCompilation(ctx, compilerProvider, compilerModel, maxOutput, user)
			if err != nil {
				return "", fmt.Errorf("compile complete guidance %s bytes %d-%d: %w", document.Path, start, end, err)
			}
			if strings.TrimSpace(result.Content) == "" || isTruncatedFinishReason(result.FinishReason) {
				return "", fmt.Errorf("guidance compiler returned an incomplete ledger for %s bytes %d-%d", document.Path, start, end)
			}
			ledger = strings.TrimSpace(result.Content)
			if provider.EstimateTokens(ledger, a.Model) > ledgerBudget {
				return "", fmt.Errorf("complete instruction ledger exceeds its %d-token continuation budget; no rules were silently dropped", ledgerBudget)
			}
			processed += end - start
			start = end
		}
	}
	if processed != set.TotalBytes() {
		return "", fmt.Errorf("guidance compiler processed %d of %d bytes", processed, set.TotalBytes())
	}
	verified := false
	for pass := 1; pass <= guidanceVerificationPasses; pass++ {
		changed := false
		for _, chunk := range chunks {
			payload, err := json.Marshal(chunk)
			if err != nil {
				return "", err
			}
			user := rootprompt.GuidanceVerificationRequest(ledger, payload)
			result, err := a.requestGuidanceCompilation(ctx, compilerProvider, compilerModel, maxOutput, user)
			if err != nil {
				return "", fmt.Errorf("verify complete guidance %s bytes %d-%d: %w", chunk.Path, chunk.StartByte, chunk.EndByte, err)
			}
			text := strings.TrimSpace(result.Content)
			if text == "COVERED" {
				continue
			}
			if text == "" || isTruncatedFinishReason(result.FinishReason) {
				return "", fmt.Errorf("guidance verifier returned an incomplete ledger for %s bytes %d-%d", chunk.Path, chunk.StartByte, chunk.EndByte)
			}
			if provider.EstimateTokens(text, a.Model) > ledgerBudget {
				return "", fmt.Errorf("verified instruction ledger exceeds its %d-token continuation budget; no rules were silently dropped", ledgerBudget)
			}
			ledger = text
			changed = true
			break
		}
		if !changed {
			verified = true
			break
		}
	}
	if !verified {
		return "", fmt.Errorf("complete instruction ledger did not stabilize after %d full-source verification passes", guidanceVerificationPasses)
	}
	return rootprompt.CompiledGuidance(set.Digest(), set.TotalBytes(), set.Manifest(), ledger), nil
}

func (a *Agent) requestGuidanceCompilation(ctx context.Context, compilerProvider *provider.Provider, compilerModel string, maxOutput int, user string) (completionResult, error) {
	compiler := NewAgent(compilerProvider, compilerModel, a.logger)
	compiler.MaxRetries = a.MaxRetries
	compiler.MaxOutputTokens = maxOutput
	return compiler.completeStreamWithOptions(ctx, []provider.ChatMessage{
		provider.NewTextMessage("system", rootprompt.GuidanceCompilerSystem()),
		provider.NewTextMessage("user", user),
	}, nil, nil, nil, nil, nil, nil, nil, nil, completionRequestOptions{toolChoice: "none", maxOutputTokens: maxOutput})
}

func (g *projectGuidance) warnOnce(emit func(AgentEvent)) {
	if g == nil || g.set == nil || g.warned || g.set.Warning() == "" {
		return
	}
	g.warned = true
	emit(AgentEvent{Type: "project_guidance_warning", Data: map[string]any{"reason": g.set.Warning()}})
}

func (g *projectGuidance) loadPaths(ctx context.Context, paths []string) (bool, error) {
	if g == nil || g.set == nil {
		return false, nil
	}
	return g.set.AddPaths(ctx, paths)
}

func (a *Agent) refreshProjectGuidance(ctx context.Context, systemPrompt string) (string, error) {
	if a.guidance == nil || a.guidance.set == nil {
		return "", nil
	}
	if systemPrompt == a.guidance.initialPrompt {
		systemPrompt = a.guidance.basePrompt
	}
	rendered, err := a.renderProjectGuidance(ctx, a.guidance.set, systemPrompt)
	if err != nil {
		return "", err
	}
	a.guidance.rendered = rendered
	a.guidance.digest = a.guidance.set.Digest()
	return rendered, nil
}

func guidanceCallPaths(calls []provider.ToolCall) []string {
	var paths []string
	appendConcrete := func(path string) {
		if path == "" || strings.Contains(path, "://") {
			return
		}
		// A glob operand governs the directories it can reach, which all lie
		// under its literal prefix. Whether the tool accepts a glob is the
		// tool's own per-call decision; one call's operand never fails a batch.
		// SplitGlobPath returns an OS-native base; keep the operand's slash
		// form so a scope is spelled the same on every platform.
		if base, _, isGlob := fileio.SplitGlobPath(path); isGlob {
			path = filepath.ToSlash(base)
		}
		paths = append(paths, path)
	}
	for _, call := range calls {
		if call.Function.Name == "apply_patch" && call.Type == "custom" {
			if patch, err := codexio.Parse(call.Function.Arguments); err == nil {
				for _, operation := range patch.Operations {
					appendConcrete(operation.Path)
					appendConcrete(operation.MoveTo)
				}
			}
			continue
		}
		var params map[string]any
		if json.Unmarshal([]byte(call.Function.Arguments), &params) != nil {
			continue
		}
		if call.Function.Name == "multi_tool_use.parallel" {
			if uses, ok := params["tool_uses"].([]any); ok {
				var children []provider.ToolCall
				for _, use := range uses {
					child, ok := use.(map[string]any)
					if !ok {
						continue
					}
					data, err := json.Marshal(child["parameters"])
					if err != nil {
						continue
					}
					name, _ := child["recipient_name"].(string)
					children = append(children, provider.ToolCall{Function: provider.FunctionCall{Name: strings.TrimPrefix(name, "functions."), Arguments: string(data)}})
				}
				paths = append(paths, guidanceCallPaths(children)...)
			}
		}
		keys := []string{"path", "file_path", "source", "destination", "cwd", "workdir"}
		if call.Function.Name == "glob_files" {
			// The glob pattern is not a filesystem scope. Only its concrete
			// search anchor participates in guidance discovery.
			keys = []string{"base_dir"}
		}
		for _, key := range keys {
			if path, ok := params[key].(string); ok {
				appendConcrete(path)
			}
		}
		if call.Function.Name == "apply_patch" {
			input, _ := params["input"].(string)
			if patch, err := codexio.Parse(input); err == nil {
				for _, operation := range patch.Operations {
					appendConcrete(operation.Path)
					appendConcrete(operation.MoveTo)
				}
			}
		}
	}
	return paths
}

// guidanceReadTools only observe the workspace or session; they cannot act on
// rules the model has not seen yet, so they need not wait for new guidance.
var guidanceReadTools = map[string]bool{
	"read_file": true, "glob_files": true, "grep_files": true, "list_directory": true,
	"recall_memory": true, "search_history": true, "get_plan": true,
	"check_async_command": true, "read_async_output": true, "reply": true,
	"board_read": true, "artifact_read": true, "agent_list": true, "agent_inspect": true,
}

func guidanceSafeRead(call provider.ToolCall) bool {
	if call.Function.Name != "multi_tool_use.parallel" {
		return guidanceReadTools[call.Function.Name]
	}
	var params struct {
		ToolUses []struct {
			Name string `json:"recipient_name"`
		} `json:"tool_uses"`
	}
	if json.Unmarshal([]byte(call.Function.Arguments), &params) != nil || len(params.ToolUses) == 0 {
		return false
	}
	for _, use := range params.ToolUses {
		if !guidanceReadTools[strings.TrimPrefix(use.Name, "functions.")] {
			return false
		}
	}
	return true
}
