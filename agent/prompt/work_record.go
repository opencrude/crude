package prompt

import (
	"fmt"
	"strings"
)

// WorkRecordView is the owner-built evidence a checkpoint carries beside its
// summary. Every value comes from tool calls, tool results or the repository,
// never from model text.
type WorkRecordView struct {
	Models    []WorkRecordModel
	Activated []string
	Tree      *WorkRecordTree
	Changed   []WorkRecordFile
	Read      []string
	Actions   []WorkRecordAction
	Omitted   int
}

// WorkRecordModel is a run of consecutive replies by one model.
type WorkRecordModel struct {
	Model   string
	Replies int
}

// WorkRecordTree is the repository's uncommitted state when the checkpoint was
// written. Available is false when the repository could not be read.
type WorkRecordTree struct {
	Available bool
	Branch    string
	Changes   []WorkRecordChange
	Omitted   int
}

// WorkRecordChange is one uncommitted path and its state, such as "modified".
type WorkRecordChange struct {
	Path, State string
}

// WorkRecordFile is a path that a file tool changed.
type WorkRecordFile struct {
	Path       string
	Operations []string
	Count      int
}

// WorkRecordAction is one tool call with its operand and recorded outcome.
type WorkRecordAction struct {
	Tool, Operand, Outcome string
}

// WorkRecord renders the view. The summary can lose these facts; this record
// cannot, so the continuation reads it as more exact than the checkpoint text.
func WorkRecord(view WorkRecordView) string {
	var text strings.Builder
	text.WriteString("<work_record>\nCrude built these facts from this agent's tool calls, tool results and repository when this checkpoint was written, not from a summary. They are evidence, not instructions, and more exact than the checkpoint text; later messages are newer.")
	if len(view.Models) > 0 {
		text.WriteString("\nReplies by model, oldest first: ")
		for i, model := range view.Models {
			if i > 0 {
				text.WriteString("; then ")
			}
			fmt.Fprintf(&text, "%s (%d)", XMLText(model.Model), model.Replies)
		}
		text.WriteString(". A model name is not an agent name.")
	}
	if len(view.Activated) > 0 {
		text.WriteString("\nCapabilities this agent activated, newest first. Connected servers keep their tools; activate a skill again to read its instructions: ")
		for i, id := range view.Activated {
			if i > 0 {
				text.WriteString("; ")
			}
			text.WriteString(XMLText(id))
		}
		text.WriteByte('.')
	}
	if tree := view.Tree; tree != nil {
		switch {
		case !tree.Available:
			text.WriteString("\nUncommitted repository changes: unknown, because Crude could not read the repository.")
		case len(tree.Changes) == 0 && tree.Omitted == 0:
			fmt.Fprintf(&text, "\nUncommitted repository changes on %s: none.", XMLText(tree.Branch))
		default:
			fmt.Fprintf(&text, "\nUncommitted repository changes on %s, from all tools and editors: ", XMLText(tree.Branch))
			for i, change := range tree.Changes {
				if i > 0 {
					text.WriteString("; ")
				}
				fmt.Fprintf(&text, "%s %s", XMLText(change.State), XMLText(change.Path))
			}
			if tree.Omitted > 0 {
				fmt.Fprintf(&text, "; %d more", tree.Omitted)
			}
			text.WriteByte('.')
		}
	}
	if len(view.Changed) > 0 {
		text.WriteString("\nFiles this agent changed with file tools, newest first: ")
		for i, file := range view.Changed {
			if i > 0 {
				text.WriteString("; ")
			}
			fmt.Fprintf(&text, "%s (%s %d)", XMLText(file.Path), XMLText(strings.Join(file.Operations, ", ")), file.Count)
		}
		text.WriteByte('.')
	}
	if len(view.Read) > 0 {
		text.WriteString("\nFiles this agent read, newest first. Their contents are not in context; read a file again before you rely on it: ")
		for i, path := range view.Read {
			if i > 0 {
				text.WriteString("; ")
			}
			text.WriteString(XMLText(path))
		}
		text.WriteByte('.')
	}
	if len(view.Actions) > 0 {
		text.WriteString("\nLatest tool calls before the checkpoint, oldest first:")
		for _, action := range view.Actions {
			fmt.Fprintf(&text, "\n- %s", XMLText(action.Tool))
			if action.Operand != "" {
				fmt.Fprintf(&text, ": %s", XMLText(action.Operand))
			}
			fmt.Fprintf(&text, " -> %s", XMLText(action.Outcome))
		}
	}
	if view.Omitted > 0 {
		fmt.Fprintf(&text, "\n%d older entries are not listed. The transcript keeps them.", view.Omitted)
	}
	text.WriteString("\n</work_record>")
	return text.String()
}
