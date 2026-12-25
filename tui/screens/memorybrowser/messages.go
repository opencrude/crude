package memorybrowser

import (
	"crude/agent/memory"
	"crude/agent/prompthistory"
)

const (
	ModeKnowledge         = "knowledge"
	ModeEpisodes          = "episodes"
	ModePrompts           = "prompts"
	MutationDeletePrompt  = "delete-prompt"
	MutationPin           = "pin"
	MutationCorrect       = "correct"
	MutationDelete        = "delete"
	MutationDeleteEpisode = "delete-episode"
	pageBrowse            = "browse"
	pageDetail            = "detail"
	pageEdit              = "edit"
	pageDelete            = "delete"
	pageMenu              = "actions"
)

type SearchMsg struct {
	Target   *Screen
	Epoch    uint64
	Sequence uint64
	Query    string
	Mode     string
	Status   string
}

type DetailMsg struct {
	Target   *Screen
	Epoch    uint64
	Sequence uint64
	ID       string
	Mode     string
	Episode  memory.Episode
}

type MutationMsg struct {
	Target           *Screen
	Epoch            uint64
	Sequence         uint64
	Kind             string
	ID               string
	ExpectedRevision int64
	Pinned           bool
	Replacement      memory.Record
	Targets          []memory.RevisionRef
}

type CancelMsg struct {
	Target *Screen
	Epoch  uint64
}

type DetailData struct {
	Record    memory.Record
	Episode   memory.Episode
	Prompt    prompthistory.Entry
	Revisions []memory.Revision
	Feedback  []memory.Feedback
	Exposures []memory.Exposure
	Standing  bool // every session gets the record
}

func (detail DetailData) ID() string {
	if detail.Record.ID != "" {
		return detail.Record.ID
	}
	if detail.Prompt.ID != "" {
		return detail.Prompt.ID
	}
	return detail.Episode.ID
}

func cloneRecord(record memory.Record) memory.Record {
	if record.ScopePaths != nil {
		record.ScopePaths = append([]string{}, record.ScopePaths...)
	}
	if record.Evidence != nil {
		record.Evidence = append([]memory.Evidence{}, record.Evidence...)
	}
	return record
}

// Removes reports whether the reviewed deletion includes id.
func (m MutationMsg) Removes(id string) bool {
	for _, ref := range m.Targets {
		if ref.ID == id {
			return true
		}
	}
	return false
}
