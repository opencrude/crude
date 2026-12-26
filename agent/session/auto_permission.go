package session

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"runtime"
	"strings"
	"time"

	rootprompt "crude/agent/prompt"
	"crude/agent/provider"
	"crude/agent/safety"
	"crude/agent/sessiondb"
	"crude/agent/turnloop"
	"crude/types/accounting"
	"crude/types/setting"
	"crude/types/usertext"
)

// reviewOverrideKey persists the session's Manual or Auto Review choice with
// the conversation, as planModeKey does for Plan mode. A restart of the core,
// such as an update restart, reopens the session with the choice the user made.
// Full Access is never saved: it needs a fresh confirmation after a restart.
const reviewOverrideKey = "review_override"

// ReviewOverride returns the live Auto Review choice, or empty for workspace policy.
func (s *Session) ReviewOverride() string {
	value := s.reviewOverride.Load()
	if value == nil {
		return ""
	}
	if *value {
		return "on"
	}
	return "off"
}

// SetReviewOverride returns the session tree to ordinary permission checks.
// This changes only the opt-in, never the reviewer connection or its limits.
func (s *Session) SetReviewOverride(mode string) error {
	if mode != "" && mode != "on" && mode != "off" {
		return usertext.InputError("Choose Manual or Auto Review.")
	}
	if err := s.beginSettingsOperation(); err != nil {
		return err
	}
	defer s.endSettingsOperation()
	s.mu.Lock()
	if mode == s.ReviewOverride() && !s.YoloEnabled() {
		s.mu.Unlock()
		return nil
	}
	var override *bool
	if mode != "" {
		override = new(mode == "on")
	}
	settings := s.reviewSettingsLocked(mode)
	if mode == "on" && (settings.AccountID == "" || settings.Model == "") {
		s.mu.Unlock()
		return usertext.InputError("Set up Errand or choose an account and model for Auto Review in Settings.")
	}
	s.mu.Unlock()
	// Save before publishing, outside mu: a failed write leaves the live
	// choice as it was. The settings operation keeps other writers out.
	var saveErr error
	if mode == "" {
		saveErr = sessiondb.DeleteRuntimeState(context.Background(), s.db, reviewOverrideKey)
	} else {
		saveErr = sessiondb.SaveRuntimeState(context.Background(), s.db, reviewOverrideKey, []byte(mode))
	}
	if saveErr != nil {
		return fmt.Errorf("save the session access choice: %w", saveErr)
	}
	s.mu.Lock()
	s.reviewOverride.Store(override)
	s.yolo.Store(false)
	s.permissionReviewRevision.Add(1)
	s.mu.Unlock()
	s.wakePermissionWaiters()
	message := "Manual approval is on for this session."
	if settings.Enabled == "on" {
		message = "Auto Review is on for this session."
	}
	if mode == "" {
		message = "This session now follows the workspace approval setting."
	}
	s.recordStatusRow("session_review", message)
	return nil
}

// loadReviewOverride restores the saved Manual or Auto Review choice of a
// resumed session. An unknown value follows the workspace setting.
func (s *Session) loadReviewOverride() error {
	value, err := sessiondb.LoadRuntimeState(context.Background(), s.db, reviewOverrideKey)
	if err != nil {
		return err
	}
	switch string(value) {
	case "on", "off":
		s.reviewOverride.Store(new(string(value) == "on"))
	default:
		s.reviewOverride.Store(nil)
	}
	return nil
}

func (s *Session) bindAgentPermissionPolicy(a *turnloop.Agent) {
	if s == nil || a == nil {
		return
	}
	a.YoloMode = s.YoloEnabled
	a.PermissionReviewer = s.permissionReviewer(a)
	a.CommandApprovals = s.permStore
	a.PermissionDecisions = s.permStore
	a.PermissionPolicyChanged = s.permissionPolicyChanged
}

// permissionPolicyChanged wakes the entire session tree when YOLO is enabled
// or Auto Review changes. Each waiting tool rechecks its own permission.
func (s *Session) permissionPolicyChanged() <-chan struct{} {
	s.permissionPolicyMu.Lock()
	defer s.permissionPolicyMu.Unlock()
	if s.permissionPolicyChange == nil {
		s.permissionPolicyChange = make(chan struct{})
	}
	return s.permissionPolicyChange
}

// publishPermissionPolicyLocked wakes waiting permission requests when the
// effective Auto Review settings changed. Requires s.mu.
func (s *Session) publishPermissionPolicyLocked(before setting.AutoPermission) {
	if s.cfg == nil || s.permissionReviewSettingsLocked() == before {
		return
	}
	s.wakePermissionWaiters()
}

func (s *Session) wakePermissionWaiters() {
	s.permissionPolicyMu.Lock()
	defer s.permissionPolicyMu.Unlock()
	if s.permissionPolicyChange != nil {
		close(s.permissionPolicyChange)
		s.permissionPolicyChange = nil
	}
}

// Every root and child owns an independent reviewer instance. There is no
// lifetime call cap or result cache: each exact call receives a fresh review.
func (s *Session) permissionReviewer(a *turnloop.Agent) turnloop.PermissionReviewer {
	return func(ctx context.Context, request turnloop.PermissionRequest, emit func(turnloop.AgentEvent)) turnloop.PermissionReview {
		ask := turnloop.PermissionReview{Decision: "ask"}
		s.mu.Lock()
		cfg := copyConfig(s.cfg)
		request.WorkspaceAgent = s.selectedMainAgent == CategoryErrand && a.Depth == 0
		settings := s.permissionReviewSettingsLocked()
		revision := s.permissionReviewRevision.Load()
		s.mu.Unlock()
		if settings.Enabled != "on" {
			return ask
		}
		if settings.Model == "" || settings.AccountID == "" {
			return turnloop.PermissionReview{Decision: "ask", Reason: "Auto Review needs a connection. Set up Errand or choose an account and model for Auto Review."}
		}
		unresolved := func(reason string) turnloop.PermissionReview {
			if settings.UnresolvedMode == "deny" {
				return turnloop.PermissionReview{Decision: "deny", Reason: reason}
			}
			return turnloop.PermissionReview{Decision: "ask", Reason: reason}
		}
		// Existing human grants keep their normal path and incur no review
		// request. Returning ask lets the authoritative permission store
		// resolve the pending prompt, rather than inventing reviewer credit.
		if s.permissionAlreadyGrantedAtRoot(a.WorkDir, request.Call.Function.Name, request.Params) {
			return ask
		}
		credentials := cfg.credentialValues()
		payload, boundary := permissionReviewPayload(a.WorkDir, request, settings.MaxInputBytes, credentials)
		if boundary != "" {
			return unresolved(boundary)
		}
		if len(settings.Instructions) > 1024 {
			return unresolved("Auto Review did not check this request: its restrictions are longer than 1024 characters. Shorten them in Settings.")
		}
		kind, kindErr := resolvePermissionModelType(ctx, cfg, settings)
		if kindErr != nil {
			if ctx.Err() != nil {
				return ask
			}
			return unresolved("Auto Review did not check this request: " + kindErr.Error())
		}
		var review turnloop.PermissionReview
		var ok bool
		if kind == setting.ModelTypeDecision {
			review, ok = runPermissionDecisionAttempts(ctx, cfg, settings, payload)
		} else {
			review, ok = runPermissionReviewAttempts(ctx, cfg, settings, rootprompt.PermissionReviewSystem(settings.Instructions), payload, a, emit)
		}
		s.mu.Lock()
		current := s.permissionReviewSettingsLocked()
		stillCurrent := s.permissionReviewRevision.Load() == revision && current == settings &&
			request.WorkspaceAgent == (s.selectedMainAgent == CategoryErrand && a.Depth == 0)
		s.mu.Unlock()
		if !stillCurrent || ctx.Err() != nil {
			return ask
		}
		if !ok {
			if review.Reason != "" {
				return unresolved(review.Reason)
			}
			return unresolved("Auto Review did not give a valid answer. Review the action before you decide.")
		}
		// The answer is for the exact bytes the reviewer saw. If the request
		// that would run is no longer the same, the answer does not apply.
		if again, boundary := permissionReviewPayload(a.WorkDir, request, settings.MaxInputBytes, credentials); boundary != "" || !bytes.Equal(again, payload) {
			return unresolved("The request changed while Auto Review checked it.")
		}
		reason := strings.TrimSpace(review.Reason)
		if review.Decision == "deny" && settings.DenyMode == "ask" {
			return turnloop.PermissionReview{Decision: "ask", Reason: "Auto Review recommends not running this. " + reason}
		}
		if review.Decision == "ask" && settings.UnresolvedMode == "deny" {
			if reason == "" {
				reason = "Auto Review was not sure that this is safe."
			}
			return turnloop.PermissionReview{Decision: "deny", Reason: reason}
		}
		if review.Decision == "ask" {
			return turnloop.PermissionReview{Decision: "ask", Reason: "Auto Review was not sure: " + reason}
		}
		return review
	}
}

func runPermissionReviewAttempts(ctx context.Context, cfg *Config, settings setting.AutoPermission, prompt string, payload []byte, a *turnloop.Agent, emit func(turnloop.AgentEvent)) (turnloop.PermissionReview, bool) {
	var last turnloop.PermissionReview
	for attempt := 0; attempt < settings.MaxAttempts; attempt++ {
		if ctx.Err() != nil {
			return turnloop.PermissionReview{}, false
		}
		p, err := cfg.providerForCategory(CategoryConfig{AccountID: settings.AccountID, Model: settings.Model, ThinkingEffort: settings.ThinkingEffort, ServiceTier: settings.ServiceTier})
		if err != nil {
			return turnloop.PermissionReview{}, false
		}
		// Review requests never inherit arbitrary template extras. Every transport
		// control below comes from the persisted Auto Review Agent settings.
		format := settings.ResponseFormat
		if format == setting.AutoPermissionFormatAuto {
			format = setting.AutoPermissionFormatPrompt
			if attempt == 0 && setting.SupportsReviewFormat(p.Protocol(), setting.AutoPermissionFormatJSONSchema) {
				format = setting.AutoPermissionFormatJSONSchema
			}
		}
		if !setting.SupportsReviewFormat(p.Protocol(), format) {
			return turnloop.PermissionReview{Reason: "This connection does not support the selected response format. Set Response format to Auto."}, false
		}
		p.SetExtraBody(permissionReviewExtraBody(p, format))
		p.SetDialSettings(provider.DialSettings{MaxAttempts: 1, RequestTimeoutSeconds: settings.TimeoutSeconds, ConnectTimeoutSeconds: settings.TimeoutSeconds})
		// SSE repeats each output item and can include encrypted reasoning.
		// Bound the wire separately from the answer we accept below.
		client, err := p.Client(provider.WithResponseLimit(1 << 20))
		if err != nil {
			last = failedReview(err)
			continue
		}

		attemptCtx, cancel := context.WithTimeout(ctx, time.Duration(settings.TimeoutSeconds)*time.Second)
		response, requestErr := client.Complete(attemptCtx, &provider.ChatRequest{
			Model:           settings.Model,
			MaxOutputTokens: settings.ReviewOutputTokens(attempt),
			Messages: []provider.ChatMessage{
				provider.NewTextMessage("system", prompt),
				provider.NewTextMessage("user", string(payload)),
			},
		})
		client.CloseIdleConnections()
		attemptErr := attemptCtx.Err()
		cancel()

		var valid bool
		last, valid = permissionReviewResponse(response, requestErr)
		if response != nil && response.Usage != nil {
			emitPermissionReviewUsage(a, p, response.Usage, valid, emit)
		}
		if valid {
			return last, true
		}
		if ctx.Err() != nil || (attemptErr != nil && !errors.Is(attemptErr, context.DeadlineExceeded)) {
			return turnloop.PermissionReview{}, false
		}
	}
	return last, false
}

// Never echo provider bodies, request arguments or credentials in a prompt.
func failedReview(err error) turnloop.PermissionReview {
	if err == nil {
		return turnloop.PermissionReview{}
	}
	if errors.Is(err, provider.ErrResponseTooLarge) {
		return turnloop.PermissionReview{Reason: "The Auto Review response was too large."}
	}
	return turnloop.PermissionReview{Reason: "Auto Review failed: " + provider.ErrorSummary(err)}
}

// resolvePermissionModelType uses the explicit model type, or the account's
// model list when the type is Automatic.
func resolvePermissionModelType(ctx context.Context, cfg *Config, settings setting.AutoPermission) (string, error) {
	p, err := cfg.providerForCategory(CategoryConfig{AccountID: settings.AccountID, Model: settings.Model})
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(settings.TimeoutSeconds)*time.Second)
	defer cancel()
	return p.ResolveModelType(ctx, settings.ModelType)
}

// runPermissionDecisionAttempts asks a typed decision model one choice
// question. It shares the attempt and timeout limits of the chat review and
// never falls back to chat.
func runPermissionDecisionAttempts(ctx context.Context, cfg *Config, settings setting.AutoPermission, payload []byte) (turnloop.PermissionReview, bool) {
	var lastErr error
	instructions, criteria := rootprompt.PermissionDecisionQuestion(settings.Instructions)
	question := map[string]provider.DecisionQuestion{"decision": {Type: "choice", Instructions: instructions, Criteria: criteria}}
	for attempt := 0; attempt < settings.MaxAttempts; attempt++ {
		if ctx.Err() != nil {
			return turnloop.PermissionReview{}, false
		}
		p, err := cfg.providerForCategory(CategoryConfig{AccountID: settings.AccountID, Model: settings.Model})
		if err != nil {
			return turnloop.PermissionReview{}, false
		}
		p.SetExtraBody(nil)
		p.SetDialSettings(provider.DialSettings{MaxAttempts: 1, RequestTimeoutSeconds: settings.TimeoutSeconds, ConnectTimeoutSeconds: settings.TimeoutSeconds})
		attemptCtx, cancel := context.WithTimeout(ctx, time.Duration(settings.TimeoutSeconds)*time.Second)
		answers, err := p.Decide(attemptCtx, string(payload), question)
		attemptErr := attemptCtx.Err()
		cancel()
		if err == nil {
			return permissionDecisionReview(answers["decision"], settings.MinAllowConfidence), true
		}
		lastErr = err
		if ctx.Err() != nil || (attemptErr != nil && !errors.Is(attemptErr, context.DeadlineExceeded)) {
			return turnloop.PermissionReview{}, false
		}
	}
	return failedReview(lastErr), false
}

// permissionDecisionReview turns the decision model's answer into a review.
// Both answers need the confidence floor: an unsure answer either way goes to
// the user.
func permissionDecisionReview(answer provider.DecisionAnswer, minConfidence int) turnloop.PermissionReview {
	percent := func(label string) int { return int(answer.Probabilities[label]*100 + 0.5) }
	floor := float64(minConfidence) / 100
	switch {
	case answer.Refused:
		return turnloop.PermissionReview{Decision: "ask", Reason: "The decision model did not answer."}
	case answer.Choice == rootprompt.PermissionDecisionAllow && answer.Probabilities[rootprompt.PermissionDecisionAllow] >= floor:
		return turnloop.PermissionReview{Decision: "allow", Reason: fmt.Sprintf("The decision model is %d%% sure that this is safe.", percent(rootprompt.PermissionDecisionAllow))}
	case answer.Choice == rootprompt.PermissionDecisionBlock && answer.Probabilities[rootprompt.PermissionDecisionBlock] >= floor:
		return turnloop.PermissionReview{Decision: "deny", Reason: fmt.Sprintf("The decision model is %d%% sure that this can cause harm that you did not ask for.", percent(rootprompt.PermissionDecisionBlock))}
	default:
		return turnloop.PermissionReview{Decision: "ask", Reason: fmt.Sprintf("The decision model was less than %d%% sure that this is safe.", minConfidence)}
	}
}

func permissionReviewExtraBody(p *provider.Provider, format string) map[string]any {
	switch format {
	case setting.AutoPermissionFormatJSONObject:
		return map[string]any{"response_format": map[string]any{"type": "json_object"}}
	case setting.AutoPermissionFormatJSONSchema:
		return p.Protocol().(provider.JSONSchemaOutput).JSONSchemaFields("permission_review", map[string]any{
			"type": "object",
			"properties": map[string]any{
				"risk_level":         map[string]any{"type": "string", "enum": []string{"low", "medium", "high", "critical"}},
				"user_authorization": map[string]any{"type": "string", "enum": []string{"high", "medium", "low", "unknown"}},
				"outcome":            map[string]any{"type": "string", "enum": []string{"allow", "deny"}},
				"rationale":          map[string]any{"type": "string"},
			},
			"required":             []string{"risk_level", "user_authorization", "outcome", "rationale"},
			"additionalProperties": false,
		})
	default:
		return nil
	}
}

func permissionReviewResponse(response *provider.ChatResponse, requestErr error) (turnloop.PermissionReview, bool) {
	if requestErr != nil || response == nil || response.Error != nil || len(response.Choices) != 1 {
		return failedReview(requestErr), false
	}
	choice := response.Choices[0]
	if len(choice.Message.ToolCalls) > 0 || choice.Message.Refusal != "" || !permissionReviewFinished(choice.FinishReason) {
		return turnloop.PermissionReview{}, false
	}
	text := choice.Message.ContentString()
	if len(text) > 16<<10 {
		return failedReview(provider.ErrResponseTooLarge), false
	}
	return parsePermissionReview(text)
}

func permissionReviewFinished(reason string) bool {
	switch strings.ToLower(strings.TrimSpace(reason)) {
	case "", "stop", "end_turn", "stop_sequence", "completed":
		return true
	default:
		return false
	}
}

// permissionReviewInput is the JSON that Auto Review judges: the exact
// action, what the command checker found, where it runs, and the user's
// requests and the agent's earlier actions, which show what the user wants.
type permissionReviewInput struct {
	Action struct {
		Tool      string         `json:"tool"`
		Arguments map[string]any `json:"arguments"`
	} `json:"action"`
	Checker struct {
		Risk string `json:"risk"`
		Says string `json:"says,omitempty"`
	} `json:"checker"`
	Environment struct {
		WorkspaceAgent bool   `json:"workspace_agent,omitempty"`
		DrivenByApp    bool   `json:"driven_by_app,omitempty"`
		OS             string `json:"os"`
		Shell          string `json:"shell,omitempty"`
		WorkspaceRoot  string `json:"workspace_root,omitempty"`
	} `json:"environment"`
	UserRequests  []string `json:"user_requests,omitempty"`
	UserDecisions []string `json:"user_decisions,omitempty"`
	RecentActions []string `json:"recent_actions,omitempty"`
}

// savedCredentialText replaces a saved credential in the requests and
// earlier actions that Auto Review sees.
const savedCredentialText = "[saved credential]"

// Every exact, non-hard-blocked operation may be reviewed. The reviewer sees
// the arguments exactly as the agent's model wrote them, so an action that
// holds a credential Crude stores stays local, and an action larger than the
// input limit stays local, as an unseen tail is never truncated. The user's
// requests and the earlier actions are context: saved credentials in them are
// replaced, and the oldest context is left out when the input is too large.
// A refusal returns the reason shown to the user, and an empty reason means
// the payload may be sent.
func permissionReviewPayload(root string, request turnloop.PermissionRequest, limit int, credentials []string) ([]byte, string) {
	if request.Risk.IsAlwaysBlocked() {
		return nil, "Auto Review cannot approve a blocked request."
	}
	redact := func(texts []string) []string {
		out := make([]string, 0, len(texts))
		for _, text := range texts {
			for _, credential := range credentials {
				text = strings.ReplaceAll(text, credential, savedCredentialText)
			}
			out = append(out, text)
		}
		return out
	}
	var input permissionReviewInput
	input.Action.Tool = request.Call.Function.Name
	input.Action.Arguments = request.Params
	input.Checker.Risk = request.Risk.String()
	input.Checker.Says = request.Reason
	input.Environment.OS = runtime.GOOS
	input.Environment.WorkspaceAgent = request.WorkspaceAgent
	input.Environment.DrivenByApp = request.DrivenByApp
	input.Environment.Shell = request.Shell
	input.Environment.WorkspaceRoot = root
	input.UserRequests = redact(request.Requests)
	input.UserDecisions = redact(request.Decisions)
	input.RecentActions = redact(request.Actions)
	for {
		payload, err := json.Marshal(input)
		if err != nil {
			return nil, "Auto Review did not check this request: Crude could not prepare it."
		}
		if len(payload) <= limit {
			for _, credential := range credentials {
				escaped, _ := json.Marshal(credential)
				if bytes.Contains(payload, escaped[1:len(escaped)-1]) {
					return nil, "Auto Review did not check this request: it contains a credential that Crude saved for an account."
				}
			}
			return payload, ""
		}
		switch {
		case len(input.RecentActions) > 0:
			input.RecentActions = input.RecentActions[1:]
		case len(input.UserRequests) > 1:
			input.UserRequests = input.UserRequests[1:]
		case len(input.UserRequests) == 1:
			input.UserRequests = nil
		case len(input.UserDecisions) > 0:
			input.UserDecisions = input.UserDecisions[1:]
		default:
			return nil, fmt.Sprintf("Auto Review did not check this request: it is larger than the %d KB input limit in Settings.", limit>>10)
		}
	}
}

// minimumCredentialBytes ignores short placeholder values, which would match
// ordinary text and are not credentials.
const minimumCredentialBytes = 8

// credentialValues returns the account credentials Crude stores: API keys,
// OAuth tokens and connection header values. They never leave Crude in a
// review request.
func (c *Config) credentialValues() []string {
	if c == nil {
		return nil
	}
	accounts := c.Accounts
	if c.AccountManager != nil {
		accounts = c.AccountManager.Snapshot()
	}
	var values []string
	add := func(value string) {
		if len(value) >= minimumCredentialBytes {
			values = append(values, value)
		}
	}
	for _, account := range accounts {
		add(account.APIKey)
		if account.OAuth != nil {
			add(account.OAuth.AccessToken)
			add(account.OAuth.RefreshToken)
			add(account.OAuth.IDToken)
		}
		for _, value := range account.Connection.Headers {
			add(value)
		}
	}
	return values
}

func parsePermissionReview(text string) (turnloop.PermissionReview, bool) {
	// Some models write a sentence or a Markdown fence around the object.
	// The answer is the one JSON object in the text.
	start, end := strings.IndexByte(text, '{'), strings.LastIndexByte(text, '}')
	if start < 0 || end < start {
		return turnloop.PermissionReview{}, false
	}
	text = text[start : end+1]
	var wire struct {
		RiskLevel         string `json:"risk_level"`
		UserAuthorization string `json:"user_authorization"`
		Outcome           string `json:"outcome"`
		Rationale         string `json:"rationale"`
	}
	decoder := json.NewDecoder(strings.NewReader(text))
	if decoder.Decode(&wire) != nil || decoder.Decode(new(any)) != io.EOF {
		return turnloop.PermissionReview{}, false
	}
	if wire.Outcome != "allow" && wire.Outcome != "deny" {
		return turnloop.PermissionReview{}, false
	}
	reason := strings.TrimSpace(wire.Rationale)
	if len(reason) > 512 {
		return turnloop.PermissionReview{}, false
	}
	if reason == "" {
		if wire.Outcome == "deny" {
			return turnloop.PermissionReview{}, false
		}
		reason = "The action is routine."
	}
	return turnloop.PermissionReview{Decision: wire.Outcome, Reason: reason}, true
}

func emitPermissionReviewUsage(a *turnloop.Agent, p *provider.Provider, usage *provider.ChatUsage, succeeded bool, emit func(turnloop.AgentEvent)) {
	outcome := accounting.Failed
	if succeeded {
		outcome = accounting.Succeeded
	}
	normalized := usage.Normalized()
	cached := normalized.PromptTokensCached
	cost, known, source := p.DispatchRate(p.Model).Cost(usage.PromptTokens, usage.CompletionTokens, cached, normalized.PromptTokensWritten, normalized.ServiceTier)
	emit(turnloop.AgentEvent{Type: "usage", Data: map[string]any{
		"request_outcome": string(outcome),
		"request_id":      fmt.Sprintf("permission-review-%s", newMessageID()), "request_kind": "permission_review",
		"provider": p.ID, "account_id": p.AccountID, "model": p.Model, "turn_generation": a.TurnGeneration, "reported_at": time.Now().UnixNano(),
		"prompt": usage.PromptTokens, "completion": usage.CompletionTokens, "prompt_cached": cached,
		"cost": cost, "cost_known": known, "cost_source": source,
		"context_prompt": 0, "context_window": 0, "estimated": false,
		"prompt_written": normalized.PromptTokensWritten, "cache_read_known": normalized.CacheReadKnown, "cache_write_known": normalized.CacheWriteKnown,
		"reasoning": normalized.ReasoningTokens, "reasoning_known": normalized.ReasoningKnown, "reasoning_in_output": normalized.ReasoningInOutput,
		"cost_upper_bound": !normalized.CacheReadKnown,
	}})
}

func (s *Session) permissionAlreadyGrantedAtRoot(root, tool string, params map[string]any) bool {
	if tool == "apply_patch" {
		return s.patchAlwaysAllowedAtRoot(root, getStrParam(params, "input"))
	}
	// Command approvals are checked by the agent before it asks for review.
	if s.permStore == nil {
		return false
	}
	path, _ := params["path"].(string)
	op := safety.OpUpdate
	if tool == "write_file" || tool == "copy_file" {
		op = safety.OpCreate
	}
	if tool == "copy_file" {
		path, _ = params["destination"].(string)
	}
	return s.permStore.IsAlwaysAllowed(op, tool, path)
}
