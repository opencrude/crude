package viewmodel

import (
	"context"
	"errors"
	"strings"

	"crude/core/shellport"
	"crude/tui/ui"
	"crude/types/usertext"
)

// openGitNewBranch asks for the name of a branch at a commit. from names the
// commit or branch as the person sees it. The new branch is the current one
// after this, unless the person says no.
func (m *App) openGitNewBranch(target gitRefTarget, commit, from string) {
	if !m.gitRefTargetCurrent(target) || commit == "" {
		return
	}
	model := ui.NewFormModel()
	name := ui.TextFieldState("name", "Name", "", "")
	name.Placeholder = "feature/name"
	model.AddField(name)
	model.AddField(ui.ReadOnlyFieldState("from", "From", from, ""))
	model.AddField(ui.BoolFieldState("switch", "Switch to it", true, ""))
	m.openGitForm(gitFormSpec{title: "New branch", submit: "Create branch", model: model, run: func(form *ui.FormModel) error {
		name, change := strings.TrimSpace(form.Field("name").Value.String()), ui.BoolFieldValue(form.Field("switch"))
		if name == "" {
			return usertext.InputError("Enter a name for the branch.")
		}
		notice := "Created branch " + name
		if change {
			notice = "Switched to the new branch " + name
		}
		return m.runGitRefMutation(target, notice, func(ctx context.Context, refs shellport.GitRefActions) error {
			if err := refs.CreateBranch(ctx, name, commit); err != nil || !change {
				return err
			}
			service, ok := refs.(shellport.GitService)
			if !ok {
				return errors.New("the branch exists now, but this repository cannot switch to it")
			}
			return service.Checkout(ctx, name)
		})
	}})
}

// openGitNewTag asks for the name of a tag at a commit. A message makes the
// tag an object of its own, with its author and date.
func (m *App) openGitNewTag(target gitRefTarget, commit string) {
	if !m.gitRefTargetCurrent(target) || commit == "" {
		return
	}
	model := ui.NewFormModel()
	name := ui.TextFieldState("name", "Name", "", "")
	name.Placeholder = "v1.0.0"
	model.AddField(name)
	model.AddField(ui.ReadOnlyFieldState("commit", "Commit", gitRefCommitDetail(commit), ""))
	message := ui.TextFieldState("message", "Message", "", "")
	message.Placeholder = "Optional"
	model.AddField(message)
	m.openGitForm(gitFormSpec{title: "New tag", submit: "Create tag", model: model, run: func(form *ui.FormModel) error {
		value := func(id string) string { return strings.TrimSpace(form.Field(id).Value.String()) }
		name, message := value("name"), value("message")
		if name == "" {
			return usertext.InputError("Enter a name for the tag.")
		}
		return m.runGitRefMutation(target, "Created tag "+name, func(ctx context.Context, refs shellport.GitRefActions) error {
			return refs.CreateTag(ctx, name, commit, message)
		})
	}})
}
