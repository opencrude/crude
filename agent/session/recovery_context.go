package session

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"time"

	"crude/agent/provider"
	"crude/agent/sessiondb"
	"crude/types/toolresult"
)

// reconcileInterruptedTools closes only missing outcomes, never rerunning a
// historical call or claiming that an unknown side effect was cancelled.
func reconcileInterruptedTools(messages []provider.ChatMessage, evidence ...provider.ChatMessage) []provider.ChatMessage {
	inFlight := make(map[string]provider.ChatMessage, len(evidence))
	for _, message := range evidence {
		if message.Role == "tool" && message.ToolCallID != "" {
			inFlight[message.ToolCallID] = message
		}
	}
	result := make([]provider.ChatMessage, 0, len(messages))
	for i := 0; i < len(messages); i++ {
		message := messages[i]
		result = append(result, message)
		if message.Role != "assistant" || len(message.ToolCalls) == 0 {
			continue
		}
		present := make(map[string]bool)
		for i+1 < len(messages) && messages[i+1].Role == "tool" {
			i++
			result = append(result, messages[i])
			present[messages[i].ToolCallID] = true
		}
		for _, call := range message.ToolCalls {
			if !present[call.ID] {
				if partial, ok := inFlight[call.ID]; ok {
					result = append(result, partial)
					continue
				}
				result = append(result, provider.ChatMessage{
					Role: "tool", ToolCallID: call.ID, ToolError: true,
					ToolOutcome: &toolresult.Outcome{State: toolresult.Uncertain, CallID: call.InternalID, Summary: "Effects are unknown. Check the affected state."},
					Content:     provider.TextContent("Outcome unknown: execution was interrupted before a durable result was recorded. This call has not been replayed."),
				})
			}
		}
	}
	return result
}

// Restore the durable accepted tail to the ordinary transcript before exposing
// a resumed session. Existing snapshots retain their identity and timestamps.
// The recovery envelope is current-format state, not a legacy fallback reader.
//
// Resume passes the transcript and identities it read in the cold snapshot.
// Without a snapshot, read the current evidence before repairing its tail.
func (s *Session) restoreRecoveryTranscript(checkpoint *sessiondb.RecoveryCheckpoint, source *sessiondb.ResumeHistory) error {
	s.msgsMu.Lock()
	defer s.msgsMu.Unlock()
	current, found, err := sessiondb.LoadContextState(s.db, s.sessionID, s.sessionID)
	if err != nil {
		return err
	}
	if current.Revision < checkpoint.ContextRevision {
		return &sessiondb.ContextRevisionConflictError{SessionID: s.sessionID, AgentID: s.sessionID, Expected: checkpoint.ContextRevision, Actual: current.Revision}
	}
	if !found && s.contextRevision != 0 {
		return &sessiondb.ContextRevisionConflictError{SessionID: s.sessionID, AgentID: s.sessionID, Expected: s.contextRevision, Actual: 0}
	}
	// Reuse exact stored row metadata. Verify both the immutable identity
	// and the messages table's projection before publishing.
	var transcript []sessiondb.TranscriptRow
	var identities sessiondb.MessageIdentities
	if source != nil {
		transcript, identities = source.Transcript, source.Identities
	} else if s.archive.tailOnly && checkpoint.ArchivePrefix != nil {
		if transcript, identities, err = sessiondb.ReadIndexedRecoverySuffix(s.db, s.sessionID, checkpoint); err != nil {
			return err
		}
	} else {
		if transcript, err = sessiondb.LoadTranscript(s.db, s.sessionID, sessiondb.TranscriptColumns); err != nil {
			return err
		}
		if identities, err = sessiondb.LoadMessageIdentities(s.db, s.sessionID, s.sessionID); err != nil {
			return err
		}
	}
	ids, entries, err := sessiondb.TranscriptEntries(transcript)
	if err != nil {
		return err
	}
	stored := make(map[string]sessiondb.ContextMessageDelta, len(ids))
	positions := make(map[string]int, len(ids))
	transcriptIDs := make([]string, 0, len(ids))
	for i, id := range ids {
		if id == "" {
			return fmt.Errorf("recovery transcript has no immutable message identity")
		}
		if _, duplicate := stored[id]; duplicate {
			return &sessiondb.ContextMessageConflictError{InternalID: id, Location: "duplicate recovery transcript"}
		}
		stored[id] = entries[i]
		positions[id] = len(transcriptIDs)
		transcriptIDs = append(transcriptIDs, id)
	}
	archive := recoveryArchiveMessages(checkpoint.Archive)
	inFlightIDs := make(map[string]provider.ChatMessage, len(checkpoint.InFlightTools))
	for _, message := range checkpoint.InFlightTools {
		if message.InternalID != "" {
			inFlightIDs[message.InternalID] = canonicalContextMessage(message)
		}
	}
	seen := make(map[string]bool, len(archive))
	lastMatched := -1
	for _, message := range archive {
		id := message.InternalID
		if id == "" {
			continue
		}
		if seen[id] {
			return &sessiondb.ContextMessageConflictError{InternalID: id, Location: "duplicate recovery archive"}
		}
		seen[id] = true
		if position, exists := positions[id]; exists {
			lastMatched = max(lastMatched, position)
		}
	}
	// A committed transcript tail can outrun settlement, but it must be a
	// proven append to this archive, never an arbitrary semantic merge.
	for position, id := range transcriptIDs {
		if seen[id] {
			continue
		}
		if position <= lastMatched || current.Revision <= checkpoint.ContextRevision {
			return fmt.Errorf("recovery archive omits committed transcript identity %q", id)
		}
		message, err := identities.Message(id)
		if err != nil {
			return fmt.Errorf("load immutable transcript identity %q: %w", id, err)
		}
		archive = append(archive, message)
	}
	args := toolCallArgsIndex(archive)
	names := make(map[string]string)
	for _, message := range archive {
		for _, call := range message.ToolCalls {
			names[call.ID] = call.Function.Name
			if call.InternalID != "" {
				names[call.InternalID] = call.Function.Name
			}
		}
	}
	when := checkpoint.Status.UpdatedAt
	if when.IsZero() {
		when = checkpoint.Status.StartedAt
	}
	if when.IsZero() {
		when = time.Now()
	}
	var deltas, verified []sessiondb.ContextMessageDelta
	var metas []sessiondb.DisplayMeta
	var turns []int
	var times []int64
	anonymous := make([]bool, len(archive))
	canonicals := make([]provider.ChatMessage, len(archive))
	for i := range archive {
		if archive[i].InternalID == "" {
			anonymous[i] = true
			archive[i].InternalID = newMessageID()
		}
		canonicals[i] = canonicalContextMessage(archive[i])
	}
	// Compare the complete stored identity, including nil-shape facts omitted
	// by ChatMessage JSON, independently of transcript projection.
	registered, err := identities.Verify(canonicals, "recovery immutable identity")
	if err != nil {
		return err
	}
	if s.archive.tailOnly && checkpoint.ArchivePrefix != nil {
		// Earlier builds repeated admitted messages of the sealed prefix after
		// it. They are verified above and stay where they were sealed.
		kept := 0
		for i, message := range archive {
			sealed := false
			if !anonymous[i] {
				if sealed, err = sessiondb.ArchiveContains(s.db, s.sessionID, *checkpoint.ArchivePrefix, message.InternalID); err != nil {
					return err
				}
			}
			if !sealed {
				archive[kept], canonicals[kept], registered[kept], anonymous[kept] = message, canonicals[i], registered[i], anonymous[i]
				kept++
			}
		}
		archive, canonicals, registered, anonymous = archive[:kept], canonicals[:kept], registered[:kept], anonymous[:kept]
	}
	for i := range archive {
		message, canonical, exists := archive[i], canonicals[i], registered[i]
		partial, capturedInFlight := inFlightIDs[message.InternalID]
		capturedInFlight = capturedInFlight && reflect.DeepEqual(partial, canonical)
		if !exists && found && !anonymous[i] && !capturedInFlight {
			return &sessiondb.ContextMessageConflictError{InternalID: message.InternalID, Location: "missing recovery immutable identity"}
		}
		if delta, inTranscript := stored[message.InternalID]; inTranscript {
			delta.Message = canonical
			if exists {
				// Its row is checked below in one read of the transcript.
				// Republishing it repeated the identity check and that read
				// row by row: on a long session that was most of a resume.
				verified = append(verified, delta)
			} else {
				deltas = append(deltas, delta)
			}
			metas = append(metas, delta.Meta)
			turns = append(turns, delta.Turn)
			times = append(times, delta.CreatedAt)
			continue
		}
		meta := sessiondb.DisplayMeta{DisplayRole: message.Role}
		if isProviderControlMessage(message) || message.Role == "system" {
			meta.ContextOnly, meta.DisplayRole = true, "hidden_runtime_context"
		}
		if message.Role == "tool" {
			meta.ToolName, meta.ToolArgs = names[toolResultKey(message)], args[toolResultKey(message)]
			if message.ToolError {
				meta.ToolStatus = "error"
			}
		}
		if message.Role == "assistant" || message.Role == "tool" {
			meta.TurnGeneration = checkpoint.Status.Generation
		}
		meta.Observed = displayTimeFor(checkpoint.DisplayTimes, message)
		meta = canonicalizeDisplayMeta(message, meta, args[toolResultKey(message)], i, when)
		metas = append(metas, meta)
		turns = append(turns, s.turnNumber)
		times = append(times, when.UnixNano())
		if !meta.ContextOnly {
			deltas = append(deltas, contextDelta(message, meta, s.turnNumber, when, checkpoint.Status.AgentID))
		}
	}
	active := checkpoint.ActiveContext
	generation, reason := max(uint64(1), checkpoint.ContextGeneration), "passive_recovery"
	if found {
		generation, reason = current.Generation, current.Reason
		if current.Revision == checkpoint.ContextRevision && !retainsContextSource(active, current.Messages) {
			return fmt.Errorf("recovery context does not retain committed revision %d", current.Revision)
		}
		active = reconcileInterruptedTools(current.Messages, checkpoint.InFlightTools...)
	}
	active = canonicalContextMessages(inheritContextMessageIDs(active, archive))
	// Compacted active contexts are not archive-shaped. Match anonymous accepted
	// outcomes by their exact canonical bytes, preserving repeated occurrences.
	if slices.ContainsFunc(active, func(message provider.ChatMessage) bool { return message.InternalID == "" }) {
		activeIDs := make(map[string]bool, len(active))
		for _, message := range active {
			activeIDs[message.InternalID] = true
		}
		anonymousIDs := make(map[string][]string)
		for _, message := range archive {
			id := message.InternalID
			if activeIDs[id] {
				continue
			}
			message = canonicalContextMessage(message)
			message.InternalID = ""
			encoded, err := json.Marshal(message)
			if err != nil {
				return err
			}
			anonymousIDs[string(encoded)] = append(anonymousIDs[string(encoded)], id)
		}
		for i, message := range active {
			if message.InternalID != "" {
				continue
			}
			encoded, err := json.Marshal(message)
			if err != nil {
				return err
			}
			ids := anonymousIDs[string(encoded)]
			if len(ids) == 0 {
				return fmt.Errorf("recovery active message has no exact archive identity")
			}
			active[i].InternalID = ids[0]
			anonymousIDs[string(encoded)] = ids[1:]
		}
	}
	if err := sessiondb.VerifyTranscriptRows(transcript, verified); err != nil {
		return err
	}
	// The transcript in memory has the form a reload gives it: the immutable
	// message with its row's display fields. The archive is stored in that
	// form too, because the next turn's checkpoint starts from it. When the
	// two differed, the first message after a revive rewrote the whole
	// archive (13,000 rows of a long session, 2.2 s).
	shown := make([]provider.ChatMessage, len(archive))
	for i := range canonicals {
		shown[i] = sessiondb.DisplayedMessage(canonicals[i], metas[i])
	}
	durable := *checkpoint
	if s.archive.tailOnly && checkpoint.ArchivePrefix != nil && *checkpoint.ArchivePrefix != s.archive.head {
		// The root may have finalized after a checkpoint but before its
		// settlement completed. The old cut was verified on read. Exclude
		// only identities already sealed by the newer publication.
		kept := 0
		for i, message := range shown {
			sealed, err := sessiondb.ArchiveContains(s.db, s.sessionID, s.archive.head, message.InternalID)
			if err != nil {
				return err
			}
			if sealed {
				continue
			}
			shown[kept], turns[kept], metas[kept], times[kept] = message, turns[i], metas[i], times[i]
			kept++
		}
		shown, turns, metas, times = shown[:kept], turns[:kept], metas[:kept], times[:kept]
		prefix := s.archive.head
		durable.ArchivePrefix = &prefix
	}
	durable.Archive, durable.ActiveContext = shown, active
	state, err := s.publishRootContext(sessiondb.ContextPublication{
		ExpectedRevision: current.Revision,
		TranscriptAppend: deltas,
		RuntimeAgentID:   checkpoint.Status.AgentID, Recovery: &durable,
		Mutation: sessiondb.ContextMutation{Replace: &sessiondb.ContextReplacement{
			Generation: generation, Reason: reason, Messages: active,
		}},
	})
	if err != nil {
		return err
	}
	s.msgs = append([]provider.ChatMessage(nil), shown...)
	s.msgTurns, s.displayMetas, s.createdAts = turns, metas, times
	checkpoint.Archive, checkpoint.ActiveContext = shown, append([]provider.ChatMessage(nil), state.Messages...)
	checkpoint.ArchivePrefix = durable.ArchivePrefix
	checkpoint.ContextRevision, checkpoint.ContextGeneration, checkpoint.ContextReason = state.Revision, state.Generation, state.Reason
	return nil
}
