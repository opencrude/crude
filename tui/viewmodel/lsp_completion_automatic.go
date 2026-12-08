package viewmodel

import (
	"context"
	"slices"
	"time"
	"unicode"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"crude/tui/editor"
	"crude/types/insight"
)

// Typing intent is view-local, not a completion over speculative source. One
// cancellable debounce survives its exact edit's acknowledgement. A later edit,
// input owner or source lifetime replaces it; there is no retry queue.
type completionIntent struct {
	editor                  *editor.Editor
	source                  insight.Source
	revision, generation    uint64
	feature                 uint64
	trigger                 insight.LSPCompletionContext
	character               string
	requiresTrigger, manual bool
	selection               codeActionSelection
	line, col               int
	due, deadline           time.Time
	cancel                  context.CancelFunc
}

type completionWakeMsg struct{}

func (l *lspFeature) cancelCompletionIntent() {
	if intent := l.completionIntent; intent != nil {
		intent.cancel()
		l.completionIntent = nil
	}
}

func (m *App) onEditorTyping(ed *editor.Editor, key tea.KeyPressMsg) {
	m.onSuggestionTyping(ed, key)
	keep := m.keepCompletionWhileTyping(ed)
	if !keep {
		m.closeCompletionPopup()
	}
	if !m.signatureEditorOwnsInput(ed) || m.ws.LSPMgr() == nil {
		return
	}
	service := m.ws.LSPMgr()
	caps := service.AssistanceCapabilities(ed.FilePath())
	if caps.SignatureHelp && (slices.Contains(caps.SignatureTriggers, key.Text) || m.automaticSignatureActive(ed)) ||
		signatureAwaitsFileServer(caps, key.Text) {
		m.queueAutomaticSignatureHelp(ed, key.Text)
	}
	if !editorTypingKey(key) || editorRetainsCompletionKeys(ed) {
		return
	}
	settings := service.Settings()
	enabled, feature := service.CompletionsState()
	if !settings.AutoComplete || !enabled || !caps.Completion && caps.Producer.InstanceID != "" {
		return
	}
	trigger := insight.LSPCompletionContext{Producer: caps.Producer, TriggerKind: insight.LSPCompletionInvoked}
	character := key.Text != "" && slices.Contains(caps.CompletionTriggers, key.Text)
	raw := ed.LineText(ed.CursorLine())
	off := editor.VisualColToByteOffset(raw, ed.CursorCol(), ed.TabWidth())
	if off <= 0 {
		return
	}
	r, _ := utf8.DecodeLastRuneInString(raw[:off])
	word := r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r)
	if !character && !word && (caps.Completion || caps.Producer.InstanceID != "" || key.Text == "") {
		return
	}
	if character {
		trigger.TriggerKind, trigger.TriggerCharacter = insight.LSPCompletionTriggerCharacter, key.Text
	} else if keep && m.lsp.completion != nil && (m.lsp.completion.set != nil && m.lsp.completion.set.Incomplete || m.lsp.completion.set == nil && m.lsp.completion.trigger.TriggerKind == insight.LSPCompletionTriggerIncomplete) {
		trigger.TriggerKind = insight.LSPCompletionTriggerIncomplete
	}
	source, _ := ed.CurrentInsightSource()
	if source.DocumentID == "" || source.Lifetime == "" || source.WorkspaceGeneration == "" {
		return
	}
	due := time.Now().Add(time.Duration(settings.CompletionDelay()) * time.Millisecond)
	ctx := m.retainCompletionIntent(ed, source, feature, trigger, key.Text, !word, false, due)
	m.editor.commands = append(m.editor.commands, func() tea.Msg {
		timer := time.NewTimer(time.Until(due))
		defer timer.Stop()
		select {
		case <-timer.C:
			return completionWakeMsg{}
		case <-ctx.Done():
			return nil
		}
	})
}

func (m *App) retainCompletionIntent(ed *editor.Editor, source insight.Source, feature uint64, trigger insight.LSPCompletionContext, character string, requiresTrigger, manual bool, due time.Time) context.Context {
	m.lsp.cancelCompletionIntent()
	base, generation := m.lspRequestContext()
	ctx, cancel := context.WithCancel(base)
	line, col := ed.LSPCursorPosition()
	m.lsp.completionIntent = &completionIntent{editor: ed, source: source, revision: ed.Revision(), generation: generation, feature: feature, trigger: trigger, character: character, requiresTrigger: requiresTrigger, manual: manual, selection: currentCodeActionSelection(ed), line: line, col: col, due: due, deadline: due.Add(10 * time.Second), cancel: cancel}
	return ctx
}

// Drain on ordinary Update messages, including the debounce wake and canonical
// publication. Reaching the timer before the edit receipt must not lose intent.
func (m *App) autoCompletionCmd(now time.Time) tea.Cmd {
	intent := m.lsp.completionIntent
	if intent == nil {
		return nil
	}
	ed := intent.editor
	source, current := ed.CurrentInsightSource()
	line, col := ed.LSPCursorPosition()
	if !m.signatureEditorOwnsInput(ed) || !intent.manual && editorRetainsCompletionKeys(ed) || currentCodeActionSelection(ed) != intent.selection ||
		!m.acceptsLSPDocument(intent.generation, intent.source.Path, ed, intent.revision) ||
		line != intent.line || col != intent.col || now.After(intent.deadline) ||
		source.WorkspaceGeneration != intent.source.WorkspaceGeneration ||
		source.DocumentID != intent.source.DocumentID || source.Lifetime != intent.source.Lifetime ||
		m.ws.LSPMgr() == nil {
		m.lsp.cancelCompletionIntent()
		return nil
	}
	service := m.ws.LSPMgr()
	enabled, feature := service.CompletionsState()
	caps := service.AssistanceCapabilities(ed.FilePath())
	if !enabled || feature != intent.feature || !intent.manual && !service.Settings().AutoComplete ||
		!intent.manual && !caps.Completion && caps.Producer.InstanceID != "" ||
		intent.trigger.Producer.InstanceID != "" && caps.Producer != intent.trigger.Producer {
		m.lsp.cancelCompletionIntent()
		return nil
	}
	if !intent.manual && !caps.Completion || now.Before(intent.due) || !current {
		return nil
	}
	owner, generation := service.ContextCursor(source.Path)
	if owner != source.WorkspaceGeneration || generation == 0 {
		return nil
	}
	trigger := intent.trigger
	// While initialization is pending, retain input intent, not a guessed
	// capability. Bind the first observed server only at actual admission.
	trigger.Producer = caps.Producer
	if intent.character != "" && slices.Contains(caps.CompletionTriggers, intent.character) {
		trigger.TriggerKind, trigger.TriggerCharacter = insight.LSPCompletionTriggerCharacter, intent.character
	} else if intent.requiresTrigger {
		m.lsp.cancelCompletionIntent()
		return nil
	}
	m.lsp.cancelCompletionIntent()
	return m.requestCompletion(!intent.manual, trigger)
}
