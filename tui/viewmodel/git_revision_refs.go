package viewmodel

import (
	tea "charm.land/bubbletea/v2"
	"context"
	"crude/core/shellport"
	"crude/tui/ui"
	"errors"
	"strings"
)

type gitAnnotationMsg struct {
	target       gitRefTarget
	name, commit string
}

func (m *App) gitCreateRefItem(target gitRefTarget, commit, label string, tag, annotated bool) ui.ContextMenuItem {
	kind := "branch"
	if tag {
		kind = "tag"
	}
	return ui.ContextMenuItem{Label: label, Detail: gitRefCommitDetail(commit), Disabled: commit == "", Action: func() {
		m.promptGitRefName(target, strings.TrimSuffix(label, "…"), "Enter a "+kind+" name for commit "+gitRefCommitDetail(commit)+".", "", func(name string) error {
			if !m.gitRefTargetCurrent(target) {
				return errors.New("the repository changed. Open the action again")
			}
			if annotated {
				m.runDetachedAsyncCmd(func() tea.Msg { return gitAnnotationMsg{target, name, commit} })
				return nil
			}
			return m.runGitRefMutation(target, "Created "+kind+" "+name, func(ctx context.Context, refs shellport.GitRefActions) error {
				if tag {
					return refs.CreateTag(ctx, name, commit, "")
				}
				return refs.CreateBranch(ctx, name, commit)
			})
		})
	}}
}
func (m *App) editTagAnnotation(msg gitAnnotationMsg) {
	if !m.gitAnswer(m.gitRefTargetCurrent(msg.target), "Could not create the tag", nil) {
		return
	}
	m.openTextPrompt(ui.TextPromptGeneric, "Annotate "+msg.name, "Enter a tag message for commit "+gitRefCommitDetail(msg.commit)+".", "", func(message string) error {
		if strings.TrimSpace(message) == "" {
			return errors.New("enter a tag message")
		}
		return m.runGitRefMutation(msg.target, "Created tag "+msg.name, func(ctx context.Context, refs shellport.GitRefActions) error {
			return refs.CreateTag(ctx, msg.name, msg.commit, message)
		})
	})
}
