package accounting

// CompactionAudit is the decision at admission and, on success, the estimated
// contents of the adopted request. It contains no prompts, commands or output.
// CommandTokens is part of RuntimeTokens, not an additional charge.
type CompactionAudit struct {
	Reason            string `json:"reason"`
	ConfiguredPercent int    `json:"configured_percent"`
	DecisionTokens    int    `json:"decision_tokens"`
	InputLimit        int    `json:"input_limit,omitempty"`
	PeakGrowth        int    `json:"peak_growth,omitempty"`
	PeakCorrection    int    `json:"peak_correction,omitempty"`
	SystemTokens      int    `json:"system_tokens,omitempty"`
	ToolTokens        int    `json:"tool_tokens,omitempty"`
	SummaryTokens     int    `json:"summary_tokens,omitempty"`
	AnsweredTokens    int    `json:"answered_tokens,omitempty"`
	PendingTokens     int    `json:"pending_tokens,omitempty"`
	WorkTokens        int    `json:"work_tokens,omitempty"`
	RuntimeTokens     int    `json:"runtime_tokens,omitempty"`
	CommandTokens     int    `json:"command_tokens,omitempty"`
	SettledCommands   int    `json:"settled_commands,omitempty"`
}

// Total counts each part of the continuation exactly once.
func (a CompactionAudit) Total() int {
	return a.SystemTokens + a.ToolTokens + a.SummaryTokens + a.AnsweredTokens +
		a.PendingTokens + a.WorkTokens + a.RuntimeTokens
}
