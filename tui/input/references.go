package input

import (
	"os"
	"sort"
	"strings"
	"unicode"

	"crude/agent/sessiondb"
	"crude/tui/ui"
	"crude/types/attachment"
)

type ReferenceStore interface {
	Reference(id string) (sessiondb.Reference, bool)
	ListReferences() []sessiondb.Reference
}

type RefRange struct {
	ID    string
	Start int
	End   int
}

func (m *Model) SetReferenceStore(store ReferenceStore) {
	if m.refStore != store {
		m.invalidatePendingPastes()
		m.promptReferenceIDs = nil
		m.input.SetAtomicRanges(nil)
	}
	m.refStore = store
}

func (m *Model) InsertReference(ref sessiondb.Reference) {
	m.insertReferenceText(ref.DisplayName(), []attachment.Target{{
		ReferenceID: ref.ID, Label: ref.DisplayName(), End: len([]rune(ref.DisplayName())),
	}})
}

// AttachReference inserts ref at the caret as its own word: a space before it
// when it would touch earlier text, and one after it so typing continues as
// prose.
func (m *Model) AttachReference(ref sessiondb.Reference) {
	label, padding := ref.DisplayName(), ""
	if before := []rune(m.input.Value()); m.input.CursorFlat() > 0 && m.input.CursorFlat() <= len(before) &&
		!unicode.IsSpace(before[m.input.CursorFlat()-1]) {
		padding = " "
	}
	m.insertReferenceText(padding+label+" ", []attachment.Target{{
		ReferenceID: ref.ID, Label: label, Start: len(padding), End: len(padding) + len([]rune(label)),
	}})
}

func (m *Model) insertReferenceText(text string, spans []attachment.Target) {
	start := m.input.CursorFlat()
	if m.input.HasActiveSelection() {
		start, _ = m.input.SelectionRange()
	}
	m.input.InsertString(text)
	atoms := m.input.AtomicRanges()
	atoms = append(atoms, m.referenceAtoms(text, spans, start)...)
	m.input.SetAtomicRanges(atoms)
	m.draftRevision++
}

// ReferenceSpans returns every draft span of one attachment.
func (m Model) ReferenceSpans(id string) []RefRange {
	var out []RefRange
	for _, rr := range m.RefRanges() {
		if rr.ID == id {
			out = append(out, rr)
		}
	}
	return out
}

// ReplaceReferenceSpans swaps every captured chip span for label ("" removes
// the attachment). Rebuild text and targets together; the caret follows the
// leftmost changed span.
func (m *Model) ReplaceReferenceSpans(spans []RefRange, label string) {
	runes := []rune(m.input.Value())
	targets := make(map[RefRange]bool, len(spans))
	for _, rr := range spans {
		targets[rr] = true
	}
	var out []rune
	var next []attachment.Target
	end, cursor := 0, -1
	for _, rr := range m.RefRanges() {
		if rr.Start < end || rr.Start >= rr.End || rr.End > len(runes) {
			continue
		}
		out = append(out, runes[end:rr.Start]...)
		token := string(runes[rr.Start:rr.End])
		if targets[rr] {
			token = label
			if cursor < 0 {
				cursor = len(out) + len([]rune(token))
			}
		}
		start := len(out)
		out = append(out, []rune(token)...)
		if len(out) > start {
			next = append(next, attachment.Target{Start: start, End: len(out), ReferenceID: rr.ID, Label: token})
		}
		end = rr.End
	}
	if cursor < 0 {
		return
	}
	out = append(out, runes[end:]...)
	m.SetReferenceDraft(string(out), next)
	m.SetCursorFlat(cursor)
}

// ReferenceTargets returns the exact authored occurrences, not every piece
// of prose that happens to match a reference's label.
func (m Model) ReferenceTargets() []attachment.Target {
	if len(m.input.AtomicRanges()) == 0 {
		return nil
	}
	runes := []rune(m.Value())
	var out []attachment.Target
	for _, span := range m.RefRanges() {
		if span.Start >= 0 && span.End > span.Start && span.End <= len(runes) {
			out = append(out, attachment.Target{Start: span.Start, End: span.End, ReferenceID: span.ID, Label: string(runes[span.Start:span.End])})
		}
	}
	return out
}

// SetReferenceDraft replaces the draft with text and exact stored targets.
// Matching prose does not acquire a reference, even if an attachment uses
// the same token somewhere else in the draft.
func (m *Model) SetReferenceDraft(text string, spans []attachment.Target) {
	m.DismissMentions()
	m.invalidatePendingPastes()
	m.historyGeneration++
	m.historyLoading = false
	m.input.SetValue(text)
	m.promptReferenceIDs = nil
	m.input.SetAtomicRanges(m.referenceAtoms(text, spans, 0))
	m.draftRevision++
	m.syncSlashState()
}

func (m *Model) referenceAtoms(text string, spans []attachment.Target, offset int) []ui.AtomicRange {
	if m.refStore == nil || len(spans) == 0 {
		return nil
	}
	runes := []rune(text)
	out := make([]ui.AtomicRange, 0, len(spans))
	end := 0
	for _, span := range spans {
		if span.ReferenceID == "" || span.Start < end || span.End <= span.Start || span.End > len(runes) ||
			string(runes[span.Start:span.End]) != span.Label {
			continue
		}
		tone := ui.ChipTone(0)
		if ref, ok := m.refStore.Reference(span.ReferenceID); !ok || !ref.Active() || ref.DisplayName() != span.Label {
			tone = ui.ChipToneError
		}
		out = append(out, ui.AtomicRange{Start: offset + span.Start, End: offset + span.End, ID: span.ReferenceID, Tone: tone})
		end = span.End
	}
	return out
}

// RemoveReference deletes an attachment's chips from the draft.
func (m *Model) RemoveReference(id string) {
	m.ReplaceReferenceSpans(m.ReferenceSpans(id), "")
}

// InsertText types text at the caret as one edit.
func (m *Model) InsertText(text string) {
	before := m.input.EditState()
	m.input.InsertString(text)
	m.recordDraftEdit(before)
}

// RefRanges projects the same chip positions used to paint and edit the draft.
func (m Model) RefRanges() []RefRange {
	if m.input == nil {
		return nil
	}
	atoms := m.input.AtomicRanges()
	ranges := make([]RefRange, len(atoms))
	for i, a := range atoms {
		ranges[i] = RefRange{ID: a.ID, Start: a.Start, End: a.End}
	}
	return ranges
}

// Pin recalled/hydrated drafts to their recorded attachment identities, so
// literal prose cannot acquire an unrelated attachment with the same label.
func (m *Model) UseReferenceIDs(ids []string) {
	m.promptReferenceIDs = make(map[string]bool, len(ids))
	for _, id := range ids {
		m.promptReferenceIDs[id] = true
	}
	m.applyReferenceRanges(nil)
	m.draftRevision++
}

func (m Model) ReferencedIDs() []string {
	ranges := m.RefRanges()
	ids := make([]string, 0, len(ranges))
	seen := make(map[string]bool, len(ranges))
	for _, rr := range ranges {
		if rr.ID == "" || seen[rr.ID] {
			continue
		}
		seen[rr.ID] = true
		ids = append(ids, rr.ID)
	}
	return ids
}

// ReplaceDraftText carries chips through the unchanged prefix and suffix of
// a staged replacement. The changed text is plain, even if it names a chip.
func (m *Model) ReplaceDraftText(text string) {
	before, after := []rune(m.Value()), []rune(text)
	prefix := 0
	for prefix < min(len(before), len(after)) && before[prefix] == after[prefix] {
		prefix++
	}
	oldEnd, newEnd := len(before), len(after)
	for oldEnd > prefix && newEnd > prefix && before[oldEnd-1] == after[newEnd-1] {
		oldEnd--
		newEnd--
	}
	var retained []attachment.Target
	for _, span := range m.ReferenceTargets() {
		switch {
		case span.End <= prefix:
		case span.Start >= oldEnd:
			span.Start += newEnd - oldEnd
			span.End += newEnd - oldEnd
		default:
			continue
		}
		retained = append(retained, span)
	}
	m.SetReferenceDraft(text, retained)
}

// applyReferenceRanges binds visible labels to the current store and allow-list.
// On an ordinary edit the engine already moved each surviving chip with its
// tone. Only a newly bound label needs its backing file checked. An explicit
// store or draft replacement refreshes all tones.
func (m *Model) applyReferenceRanges(known []ui.AtomicRange) {
	if m.refStore == nil {
		m.input.SetAtomicRanges(nil)
		return
	}
	refs := m.refStore.ListReferences()
	if m.promptReferenceIDs != nil {
		var selected []sessiondb.Reference
		for _, ref := range refs {
			if m.promptReferenceIDs[ref.ID] {
				selected = append(selected, ref)
			}
		}
		refs = selected
	}
	ranges := FindRefRanges(m.input.Value(), refs)
	tones := make(map[string]ui.ChipTone, len(known))
	for _, a := range known {
		tones[a.ID] = a.Tone
	}
	atomic := make([]ui.AtomicRange, len(ranges))
	for i, rr := range ranges {
		tone, ok := tones[rr.ID]
		if !ok {
			if ref, ok := refByID(refs, rr.ID); !ok || refFileMissing(ref) {
				tone = ui.ChipToneError
			}
			tones[rr.ID] = tone
		}
		atomic[i] = ui.AtomicRange{Start: rr.Start, End: rr.End, ID: rr.ID, Tone: tone}
	}
	m.input.SetAtomicRanges(atomic)
}

// refFileMissing reports whether a file-backed reference points at a path
// that no longer exists. Such chips render in the error tone so a stale
// attachment is visible instead of silently submitting a dead reference.
func refFileMissing(ref sessiondb.Reference) bool {
	switch ref.Kind {
	case sessiondb.KindPastedImage, sessiondb.KindSelectedFile, sessiondb.KindPastedTextFile:
	default:
		return false
	}
	if ref.FilePath == "" {
		return false
	}
	if _, err := os.Stat(ref.FilePath); err != nil {
		return true
	}
	return false
}

func FindRefRanges(text string, refs []sessiondb.Reference) []RefRange {
	// Build label→ID map for fast lookup
	labelMap := make(map[string]string, len(refs))
	for _, ref := range refs {
		if !ref.Active() || ref.Kind.IsCapabilityMention() {
			continue
		}
		label := ref.DisplayName()
		if label != "" {
			labelMap[label] = ref.ID
		}
	}
	if len(labelMap) == 0 {
		return nil
	}

	// Single-pass scan for bracket-delimited tokens: O(N + M)
	var ranges []RefRange
	runes := []rune(text)
	for i := 0; i < len(runes); i++ {
		if runes[i] != '[' {
			continue
		}
		// Find closing bracket
		end := -1
		for j := i + 1; j < len(runes); j++ {
			if runes[j] == ']' {
				end = j + 1 // include the closing bracket
				break
			}
		}
		if end == -1 {
			continue // unclosed bracket, skip
		}
		label := string(runes[i:end])
		if id, ok := labelMap[label]; ok {
			ranges = append(ranges, RefRange{ID: id, Start: i, End: end})
			i = end - 1 // advance past this match
		}
	}

	sort.Slice(ranges, func(i, j int) bool { return ranges[i].Start < ranges[j].Start })
	return ranges
}

func ExpandReferences(text string, refs []sessiondb.Reference) string {
	ranges := FindRefRanges(text, refs)
	if len(ranges) == 0 {
		return text
	}
	sort.Slice(ranges, func(i, j int) bool { return ranges[i].Start < ranges[j].Start })
	runes := []rune(text)
	var b strings.Builder
	last := 0
	for _, rr := range ranges {
		if rr.Start < last {
			continue
		}
		b.WriteString(string(runes[last:rr.Start]))
		if ref, ok := refByID(refs, rr.ID); ok && ref.Active() {
			b.WriteString(ref.AgentText())
		} else {
			b.WriteString("[Removed reference: ")
			b.WriteString(rr.ID)
			b.WriteString("]")
		}
		last = rr.End
	}
	b.WriteString(string(runes[last:]))
	return b.String()
}

func DisplayReferences(text string, refs []sessiondb.Reference) string {
	ranges := FindRefRanges(text, refs)
	if len(ranges) == 0 {
		return text
	}
	sort.Slice(ranges, func(i, j int) bool { return ranges[i].Start < ranges[j].Start })
	runes := []rune(text)
	var b strings.Builder
	last := 0
	for _, rr := range ranges {
		if rr.Start < last {
			continue
		}
		b.WriteString(string(runes[last:rr.Start]))
		if ref, ok := refByID(refs, rr.ID); ok && ref.Active() {
			b.WriteString(ref.DisplayName())
		} else {
			b.WriteString("[Removed Reference]")
		}
		last = rr.End
	}
	b.WriteString(string(runes[last:]))
	return b.String()
}

// StripUnresolvedReferences was removed: hydration now removes dead chips by
// their persisted spans (composerDraftSnapshot.Spans), which cannot confuse
// user-typed bracketed prose with attachment tokens.

func refByID(refs []sessiondb.Reference, id string) (sessiondb.Reference, bool) {
	for _, ref := range refs {
		if ref.ID == id {
			return ref, true
		}
	}
	return sessiondb.Reference{}, false
}
