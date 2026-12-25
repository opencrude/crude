package workspace

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"crude/agent/memory"
	"crude/text/textsearch"
)

const memoryServiceTimeout = 5 * time.Second

var ErrMemoryUnavailable = errors.New("workspace memory is unavailable; reopen the workspace to retry")

type MemoryDetail struct {
	Record    memory.Record
	Revisions []memory.Revision
	Feedback  []memory.Feedback
	Exposures []memory.Exposure
	// Standing says that every session gets the record.
	Standing bool
}

// ReadMemory collects what a store knows about one record.
func ReadMemory(ctx context.Context, store *memory.Store, id string) (detail MemoryDetail, err error) {
	if detail.Record, err = store.Get(ctx, id); err != nil {
		return detail, err
	}
	if detail.Revisions, err = store.Revisions(ctx, id); err != nil {
		return detail, err
	}
	if detail.Feedback, err = store.FeedbackForMemory(ctx, id, 100); err != nil {
		return detail, err
	}
	if detail.Exposures, err = store.ExposuresForMemory(ctx, id, 100); err != nil {
		return detail, err
	}
	standing, err := store.Standing(ctx)
	detail.Standing = slices.ContainsFunc(standing, func(r memory.ScoredRecord) bool { return r.ID == id })
	return detail, err
}

func (w *Workspace) MemoryAvailable() bool {
	return w != nil && w.WorkspaceDB != nil && w.WorkspaceDB.Memory != nil
}

func (w *Workspace) SearchMemories(ctx context.Context, query memory.ListQuery) ([]memory.ScoredRecord, error) {
	if !w.MemoryAvailable() {
		return nil, ErrMemoryUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, memoryServiceTimeout)
	defer cancel()
	return w.WorkspaceDB.Memory.List(ctx, query)
}

func (w *Workspace) SearchMemoryEpisodes(ctx context.Context, query string, limit int) ([]memory.Episode, error) {
	if !w.MemoryAvailable() {
		return nil, ErrMemoryUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, memoryServiceTimeout)
	defer cancel()
	episodes, err := w.WorkspaceDB.Memory.Episodes(ctx, "", limit)
	if err != nil {
		return nil, err
	}
	query = strings.TrimSpace(query)
	match := textsearch.CompileFilter(query)
	if query == "" {
		return episodes, nil
	}
	filtered := make([]memory.Episode, 0, len(episodes))
	for _, episode := range episodes {
		fields := []string{episode.ID, episode.SessionID, episode.Situation, episode.Method, episode.Outcome, episode.Conditions}
		for _, evidence := range episode.Evidence {
			fields = append(fields, evidence.Summary, evidence.MessageID, evidence.ToolCallID)
		}
		if match.MatchRow(fields...) {
			filtered = append(filtered, episode)
		}
	}
	return filtered, nil
}

func (w *Workspace) InspectMemory(ctx context.Context, id string) (MemoryDetail, error) {
	if !w.MemoryAvailable() {
		return MemoryDetail{}, ErrMemoryUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, memoryServiceTimeout)
	defer cancel()
	return ReadMemory(ctx, w.WorkspaceDB.Memory, id)
}

func (w *Workspace) PinMemory(ctx context.Context, id string, expectedRevision int64, pinned bool) error {
	if !w.MemoryAvailable() {
		return ErrMemoryUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, memoryServiceTimeout)
	defer cancel()
	return w.WorkspaceDB.Memory.SetPinned(ctx, id, expectedRevision, pinned, memory.ActorUser)
}

// DeleteMemory removes the reviewed revisions as one transaction in the workspace store.
func (w *Workspace) DeleteMemory(ctx context.Context, targets []memory.RevisionRef) error {
	if !w.MemoryAvailable() {
		return ErrMemoryUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, memoryServiceTimeout)
	defer cancel()
	return w.WorkspaceDB.Memory.DeleteRecords(ctx, targets)
}

// DeleteMemoryEpisode removes the selected episode IDs from the workspace store.
func (w *Workspace) DeleteMemoryEpisode(ctx context.Context, ids []string) error {
	if !w.MemoryAvailable() {
		return ErrMemoryUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, memoryServiceTimeout)
	defer cancel()
	return w.WorkspaceDB.Memory.DeleteEpisodes(ctx, ids)
}

func (w *Workspace) CorrectMemory(ctx context.Context, replacement memory.Record) (memory.Record, error) {
	if !w.MemoryAvailable() {
		return memory.Record{}, ErrMemoryUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, memoryServiceTimeout)
	defer cancel()
	replacement.Source = memory.SourceUser
	return w.WorkspaceDB.Memory.Update(ctx, replacement.ID, replacement, memory.ActorUser, "")
}
