package session

import (
	"context"

	rootprompt "crude/agent/prompt"
	"crude/agent/tools"
)

// ExecuteToolForTest runs one tool through the session's real tool pipeline
// (the same closure installed on agents created by newAgent). Tests use this
// to drive read_file/execute_command exactly as the model would.
func (s *Session) ExecuteToolForTest(ctx context.Context, tool string, params map[string]any) (tools.ToolResult, error) {
	if s == nil {
		return tools.ToolResult{}, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return s.toolFnForTest()(ctx, tool, params)
}

// toolFnForTest materializes the per-turn tool closure without running a
// provider round trip. It must stay test-only.
func (s *Session) toolFnForTest() func(ctx context.Context, tool string, params map[string]any) (tools.ToolResult, error) {
	return s.newToolFn()
}

func (s *Session) systemPrompt(multiAgent bool) string {
	model := ""
	if s != nil && s.cfg != nil {
		model = s.ModelName()
	}
	return s.systemPromptForModel(multiAgent, model)
}

// newToolFn builds the session tool closure shared by every agent this
// session creates. The closure reads multi-agent mode at call time.
func (s *Session) newToolFn() func(ctx context.Context, tool string, params map[string]any) (tools.ToolResult, error) {
	modalities := []string(nil)
	if s.cfg != nil {
		modalities = s.cfg.ActiveDefaultCategory().ModelModalities
	}
	return s.buildToolFn(s.provider, modalities)
}

// systemPromptForModel builds the root system prompt for model.
func (s *Session) systemPromptForModel(multiAgent bool, model string) string {
	var cfg *Config
	if s != nil {
		s.mu.Lock()
		if s.cfg != nil {
			cfg = copyConfig(s.cfg)
		}
		s.mu.Unlock()
	}
	return rootprompt.BuildRoot(s.rootOptions(cfg, multiAgent, false, nil, model, s.WorkDir()))
}
