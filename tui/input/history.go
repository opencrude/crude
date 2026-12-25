package input

import (
	"strings"

	"crude/agent/prompthistory"
	"crude/types/attachment"
)

type HistoryRecallEvent struct {
	Entry      prompthistory.Entry
	Generation uint64
}

func (HistoryRecallEvent) event() {}

// RecallPrompt starts loading a history entry and returns the event that carries its generation.
func (m *Model) RecallPrompt(entry prompthistory.Entry) HistoryRecallEvent {
	m.historyGeneration++
	m.historyLoading = true
	m.draftRevision++ // explicit recall intent outranks an older cold draft load
	return HistoryRecallEvent{Entry: entry.Clone(), Generation: m.historyGeneration}
}

// HistoryRecallCurrent reports whether this draft still awaits the given recall.
func (m Model) HistoryRecallCurrent(generation uint64) bool {
	return m.historyLoading && generation == m.historyGeneration
}

// RecallPending reports a chosen prompt that is not in the draft yet. Send
// waits for it: the draft still has the text from before.
func (m Model) RecallPending() bool { return m.historyLoading }

// FinishHistoryRecall settles the current recall and applies its text and
// attachments only on success. A stale completion leaves the draft unchanged.
func (m *Model) FinishHistoryRecall(generation uint64, text string, spans []attachment.Target, success bool) bool {
	if !m.HistoryRecallCurrent(generation) {
		return false
	}
	m.historyLoading = false
	if success {
		m.SetReferenceDraft(text, spans)
	}
	return true
}

// BrowsingHistory reports whether the draft shows a prompt of the history that
// the person has not changed.
func (m Model) BrowsingHistory() bool { return m.histIdx >= 0 }

func (m *Model) browseHistoryUp() Event {
	if len(m.history) == 0 {
		return nil
	}
	if m.histIdx == -1 {
		m.histDraft = m.input.Value()
		m.histDraftTargets = m.ReferenceTargets()
		if strings.Contains(m.histDraft, "\n") {
			m.histPrefix = ""
		} else {
			m.histPrefix = strings.TrimSpace(m.histDraft)
		}
	}
	idx := m.findHistoryIndex(m.histIdx)
	if idx < 0 {
		return nil
	}
	m.histIdx = idx
	return m.RecallPrompt(m.history[m.histIdx])
}

func (m *Model) browseHistoryDown() Event {
	if m.histIdx < 0 {
		return nil
	}
	next := m.findHistoryDown(m.histIdx)
	if next < 0 {
		m.resetHistory()
		return nil
	}
	m.histIdx = next
	return m.RecallPrompt(m.history[m.histIdx])
}

func (m *Model) findHistoryIndex(startIdx int) int {
	start := len(m.history) - 1
	if startIdx >= 0 && startIdx < len(m.history) {
		start = startIdx - 1
	}
	for i := start; i >= 0; i-- {
		if m.histPrefix == "" || strings.HasPrefix(strings.ToLower(m.history[i].Text), strings.ToLower(m.histPrefix)) {
			return i
		}
	}
	return -1
}

func (m *Model) findHistoryDown(startIdx int) int {
	for i := startIdx + 1; i < len(m.history); i++ {
		if m.histPrefix == "" || strings.HasPrefix(strings.ToLower(m.history[i].Text), strings.ToLower(m.histPrefix)) {
			return i
		}
	}
	return -1
}

func (m *Model) resetHistory() {
	if m.histIdx >= 0 && m.histIdx < len(m.history) {
		m.SetReferenceDraft(m.histDraft, m.histDraftTargets)
	}
	m.histDraft = ""
	m.histDraftTargets = nil
	m.histPrefix = ""
	m.histIdx = -1
}
