package settingspages

import (
	"fmt"
	"strings"

	"crude/tui/ui"
	"crude/types/control"
)

// These are persisted JSON leaves from the collectors, not accessible labels.
var controlFieldPaths = map[int]map[string]string{
	catLSP:        {fieldAnalysisTrust: "analysis.trust", "enabled": "lsp.enabled", "auto-detect": "lsp.auto_detect", "start-on-open": "lsp.start_on_open", "debounce": "lsp.update_debounce_ms", "diagnostics": "lsp.diagnostics", "completions": "lsp.completions", "auto-complete": "lsp.auto_complete", "completion-delay": "lsp.completion_delay_ms", "completion-accept": "lsp.completion_accept", "project-check": "lsp.project_check", "hover": "lsp.hover", "goto-definition": "lsp.goto_definition", "find-references": "lsp.find_references", "outline": "lsp.document_outline", "rename": "lsp.rename", "inlay-hints": "lsp.inlay_hints", "min-severity": "lsp.min_severity", "diag-editor": "lsp.diag_in_editor", "diag-tree": "lsp.diag_in_tree", "diag-status": "lsp.diag_in_status", "max-servers": "lsp.max_servers", "idle-timeout": "lsp.idle_timeout_seconds", "max-document": "lsp.max_document_bytes", "server-threads": "lsp.server_threads", "server-memory": "lsp.server_memory_mb"},
	catEditor:     {"tab-size": "editor.tab_size", "word-wrap": "editor.word_wrap", fieldWordWrapColumn: "editor.word_wrap_column", "line-numbers": "editor.line_numbers", "syntax-theme": "editor.syntax_theme", "render-whitespace": "editor.render_whitespace", "auto-save": "editor.auto_save", "auto-save-delay": "editor.auto_save_delay", "format-on-save": "editor.format_on_save", "new-file-encoding": "editor.new_file_encoding", "text-direction": "editor.text_direction", "markdown-view": "editor.markdown_view", "markdown-headings": "editor.markdown_headings", "document-colors": "editor.document_colors"},
	catAppearance: {"preset": "theme.preset", "frame-top": "theme.pad_top", "frame-bottom": "theme.pad_bottom", "frame-left": "theme.pad_left", "frame-right": "theme.pad_right", "settings-window": "ui.settings_window", "context-help": "ui.context_help", "chat-view": "ui.chat_view", "sidebar-width": "ui.sidebar_width", "usage-ring": "ui.show_usage_ring", "show-hidden": "ui.show_hidden_files", "show-icons": "ui.show_icons", "nerd-font": "ui.use_nerd_font", "git-status": "ui.show_git_status", "diagnostics": "ui.show_diagnostics", "right-to-left": "ui.right_to_left", "caret-movement": "ui.caret_movement"},
	catUI: {fieldUpdatesMode: "updates.mode", "attachment-open": "ui.attachment_open",
		fieldOtherSessions: "history.enabled", fieldOtherAgents: "history.hidden_sources", fieldOtherFolders: "history.folders"},
	catErrandPage: {fieldPredictionMode: "prediction.mode", fieldPredictionLimit: "prediction.hourly_token_limit", fieldErrandQuiet: "agents.errand_quiet", fieldErrandOffers: "agents.errand_project_offers", fieldErrandLooks: "lsp.ask_errand"},
	catCompaction: {fieldCompactWriter: "agents.compaction.writer", fieldCompactManual: "agents.compaction.manual", fieldCompactAuto: "agents.compaction.percent", fieldCompactAt: "agents.compaction.percent", fieldCompactPrepare: "agents.compaction.prepare", fieldCompactErrand: "agents.compaction.errand_after_work", fieldCompactKeep: "agents.compaction.keep_tokens", fieldCompactRecord: "agents.compaction.work_record"},
	catMemory:     {"auto-recall": "memory.auto_recall", "recall-budget": "memory.recall_budget_tokens", "recall-limit": "memory.recall_limit", "auto-extract": "memory.auto_extract", "extract-every": "memory.extract_every_turns", "consolidation": "memory.consolidation"},
	catHistory:    {fieldHistoryEnabled: "local_history.enabled", fieldHistoryGitIgnore: "local_history.use_gitignore", fieldHistoryExternal: "local_history.capture_external_changes", fieldHistorySafety: "local_history.safety_snapshot_before_restore", fieldHistoryMaxFile: "local_history.max_file_size_mb", fieldHistoryDebounce: "local_history.debounce_ms", fieldHistoryReconcile: "local_history.reconcile_interval_seconds", fieldHistoryKeepHours: "local_history.retention_keep_hours", fieldHistoryKeepDaily: "local_history.retention_keep_daily", fieldHistoryMaxSnaps: "local_history.retention_max_snapshots", fieldHistoryBudget: "local_history.storage_budget_mb", fieldHistoryIgnores: "local_history.extra_ignore_patterns"},
	catTerminal:   {fieldTerminalShell: "terminal.shell", fieldTerminalCommand: "terminal.command", fieldTerminalArgs: "terminal.args", fieldTerminalLogin: "terminal.login_shell", fieldTerminalEnv: "terminal.environment", fieldTerminalPlacement: "terminal.placement", fieldTerminalScrollback: "terminal.scrollback_lines", fieldTerminalRTL: "terminal.right_to_left"},
	catGit: {fieldGitFetch: "git.fetch_minutes", fieldGitPull: "git.pull", fieldGitMessages: "git.commit_messages", fieldGitRules: "git.message_rules", fieldGitSignOff: "git.sign_off", fieldGitFormat: "git.format_before_commit",
		fieldGitCommits: "safety.agent_commits", fieldGitPushes: "safety.agent_pushes", fieldLFSConfirm: "ui.skip_lfs_track_confirmation"},
	catVoice: {fieldVoiceEngine: "voice.engine", fieldVoiceTurns: "voice.turns", fieldVoiceRead: "voice.read_replies", fieldVoiceLanguage: "voice.language", fieldVoiceAgents: "voice.agents", fieldVoiceHear: "voice.hear_voice",
		"voice-conversation-account": "voice.conversation.account_id", "voice-conversation-model": "voice.conversation.model", "voice-conversation-voice": "voice.conversation.voice", "voice-conversation-style": "voice.conversation.style", "voice-conversation-speed": "voice.conversation.speed",
		"voice-speech-account": "voice.speech.account_id", "voice-speech-model": "voice.speech.model", "voice-speech-voice": "voice.speech.voice", "voice-speech-style": "voice.speech.style", "voice-speech-speed": "voice.speech.speed",
		"voice-transcription-account": "voice.transcription.account_id", "voice-transcription-model": "voice.transcription.model"},
	catNotifications: {fieldNotifyEnabled: "ui.desktop_notifications.enabled", fieldNotifyInput: "ui.desktop_notifications.input", fieldNotifyStopped: "ui.desktop_notifications.stopped", fieldNotifyFinished: "ui.desktop_notifications.finished", fieldNotifySound: "ui.desktop_notifications.sound", fieldNotifyAway: "ui.desktop_notifications.away_minutes"},
}

func agentControlPath(category int, id string) string {
	for _, role := range agentRoles {
		if role.index == category {
			return agentFieldPath(strings.Join(role.path(), "."), id)
		}
	}
	return ""
}

func agentFieldPath(root, id string) string {
	if id == fieldAgentShell {
		// One shell runs every agent's commands; it is not a role setting.
		return "agents.shell"
	}
	if id == fieldWorkMessages {
		return "agents.work_messages"
	}
	if id == fieldMaxWait {
		// One bound applies to every agent's waits.
		return "agents.max_wait_minutes"
	}
	leaf := map[string]string{fieldConnection: "account_id", fieldModel: "Model", fieldThinkingEffort: "ThinkingEffort", "agent-description": "Description", "agent-instructions": "Instructions", fieldCtxWindow: "ModelContextWindow", fieldMaxOutput: "ModelMaxOutput", fieldTemperature: "ModelTemperature", fieldTopP: "ModelTopP", fieldContextCompaction: "context_compaction_percent", "context-retention-tokens": "context_retention_tokens", fieldServiceTier: "service_tier", fieldMultiAgent: "multi_agent", fieldMaxSubAgents: "MaxConcurrent"}[id]
	if strings.HasPrefix(id, fieldModalityPrefix) {
		leaf = "ModelModalities"
	}
	if leaf == "" {
		return ""
	}
	return root + "." + leaf
}

func (s *WorkspaceSettingsSurface) controlField(id ui.ComponentID) (*ui.FieldState, string) {
	if s.model == nil {
		return nil, ""
	}
	if s.agents != nil && s.agents.draft != nil && s.ActiveForm() == s.agents.form {
		// Tab changes keep the draft, not the controls of the previous tab.
		for _, field := range s.agents.form.FieldStates() {
			if id != ui.NewID(s.agents.form.ID(), field.ID) {
				continue
			}
			if s.agents.pageShown != nil {
				return field, controlFieldPaths[s.model.selected][field.ID]
			}
			if s.agents.roleIndex == catAutoReviewPolicy {
				return field, "safety.auto_permission"
			}
			if name, ok := strings.CutPrefix(field.ID, "recall-"); ok && s.agents.roleIndex == catMemory {
				return field, "memory.recall_" + name
			}
			path := agentControlPath(s.agents.roleIndex, field.ID)
			if s.agents.roleIndex < 0 {
				path = agentFieldPath("agents.agent_profiles."+s.agents.id, field.ID)
			}
			if path == "" {
				return field, "agents.unknown"
			}
			return field, path
		}
		return nil, ""
	}
	if s.lsp != nil && s.lsp.draft != nil {
		for _, field := range s.lsp.draft.Fields() {
			if id == ui.NewID(s.lsp.form.ID(), field.ID) {
				leaf := map[string]string{lspFieldID: "id", lspFieldEnabled: "enabled", lspFieldCommand: "command", lspFieldArgs: "args", lspFieldExtensions: "extensions", lspFieldLanguageID: "language_id", lspFieldRootMarkers: "root_markers", lspFieldEnvironment: "environment", lspFieldSettings: "settings", lspFieldInitOptions: "initialization_options"}[field.ID]
				if leaf == "" {
					return field, ""
				}
				return field, "lsp.languages." + s.lsp.editing + "." + leaf
			}
		}
	}
	for _, field := range s.model.categories[s.model.selected].Form.Fields() {
		if id != ui.NewID(s.form.ID(), field.ID) {
			continue
		}
		path := controlFieldPaths[s.model.selected][field.ID]
		if path == "" {
			path = agentControlPath(s.model.selected, field.ID)
		}
		// Sensitive collectors are closed containers; unknown ordinary leaves are
		// deliberately unavailable until their exact collector mapping is added.
		if path == "" {
			switch s.model.selected {
			case catAccounts:
				path = "accounts"
			case catSafety, catAutoReviewPolicy:
				path = "safety"
			case catNetworkConnection, catNetworkProxy, catNetworkCertificates, catNetworkRemoteAccess:
				path = "network"
			case catAcquisition:
				path = "capabilities"
			}
		}
		return field, path
	}
	return nil, ""
}

// ControlMetadata resolves the effect of one control operation on a page.
// Every value saves on its own, so a field's own path decides whether an
// agent may change it.
func (s *WorkspaceSettingsSurface) ControlMetadata(id ui.ComponentID, action string) (control.Effect, bool, error) {
	if s.model == nil {
		return "", false, fmt.Errorf("settings owner unavailable")
	}
	if strings.HasPrefix(action, "settings.remote.") || strings.HasPrefix(action, "remotes.host.") || strings.HasPrefix(action, "settings.certificate.") {
		return control.Authority, true, nil
	}
	if id == s.agents.filter.ID() || id == s.lsp.filter.ID() {
		return control.Write, false, nil
	}
	if field, path := s.controlField(id); field != nil {
		if field.IsSection() && action == ui.ActionToggleSection {
			return control.Write, false, nil
		}
		if path == "" {
			return "", false, fmt.Errorf("settings field has no canonical path")
		}
		human := field.Type == ui.FieldPassword || control.SettingsAuthority(path)
		if human {
			return control.Authority, true, nil
		}
		return control.Write, false, nil
	}
	switch action {
	case "settings.reset":
		// Reset removes stored choices.
		return control.Authority, true, nil
	case "settings.cancel", "agents.back", "lsp.cancel", "settings.account.cancel-edit":
		// Values save on their own. Closing over an unfinished editor discards
		// a person's work, which is theirs to decide.
		if s.unfinishedEditor() != "" {
			return control.Authority, true, nil
		}
		return control.Write, false, nil
	case "settings.find", "settings.find.jump", "settings.find.back", "settings.categories", "settings.lsp.servers", "agents.edit", "tabs.activate", "lsp.edit":
		return control.Write, false, nil
	case "agents.add.confirm", "lsp.add.confirm":
		return control.Authority, true, nil
	}
	return "", false, nil
}

func (s *WorkspaceSettingsSurface) ControlValueAllowed(id ui.ComponentID) bool {
	field, path := s.controlField(id)
	// Protocol objects can contain opaque server-specific credentials. Their
	// field type is not a reliable secret annotation, so never release the blob.
	if strings.HasPrefix(path, "lsp.languages.") && (strings.HasSuffix(path, ".settings") || strings.HasSuffix(path, ".initialization_options")) {
		return false
	}
	return field != nil && path != "" && field.Type != ui.FieldPassword && !control.SettingsAuthority(path)
}

// ControlActionOutcome reports whether a synchronous entity decision actually
// completed. A handled validation failure is useful for human focus routing,
// but is not an applied semantic operation.
func (s *WorkspaceSettingsSurface) ControlActionOutcome(action string) error {
	if action != "agents.add.confirm" {
		return nil
	}
	if s.agents == nil || s.agents.draft == nil {
		return nil
	}
	for _, field := range s.agents.draft.Fields() {
		if field.HasErrors() {
			return fmt.Errorf("agent was not added: %s: %s", field.Label, strings.Join(field.Errors, "; "))
		}
	}
	return fmt.Errorf("agent was not added")
}

// ControlEditGeneration changes with any edit on the page or its editors.
func (s *WorkspaceSettingsSurface) ControlEditGeneration() uint64 {
	if s.model == nil {
		return 0
	}
	var generation uint64
	for _, category := range s.model.categories {
		if category.Form != nil {
			generation += category.Form.EditGeneration()
		}
	}
	if s.agents.draft != nil {
		generation += s.agents.draft.EditGeneration()
	}
	if s.model.capabilityDraft != nil {
		generation += s.model.capabilityDraft.EditGeneration()
	}
	if s.lsp != nil && s.lsp.draft != nil {
		generation += s.lsp.draft.EditGeneration()
	}
	return generation
}
