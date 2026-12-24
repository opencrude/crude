package viewmodel

import (
	"bytes"
	"fmt"
	"strings"
	"unicode"

	"crude/workspace/gitrepo"

	"crude/tui/ui"
	"crude/types/usertext"
)

// The input is the reviewed index, not working files or dirty editor text.
func gitCommitWarnings(review gitrepo.CommitReview, detached bool) []string {
	var out []string
	if detached {
		out = append(out, "No branch will point to this commit.")
	}
	for _, c := range review.Comparisons {
		if !c.AfterPresent {
			continue
		}
		name := gitRefStashSubject(c.Path)
		if c.AfterSize > 50<<20 && !c.LFS {
			out = append(out, name+" is large. Git LFS can suit it better.")
		}
		if !c.Binary && bytes.Contains(c.After, []byte("\r\n")) {
			out = append(out, name+" has Windows line endings (CRLF).")
		}
		if !c.Binary && bytes.Count(c.After, []byte("TODO")) > bytes.Count(c.Before, []byte("TODO")) {
			out = append(out, name+" has a new TODO.")
		}
		for part := range strings.SplitSeq(c.Path, "/") {
			base, _, _ := strings.Cut(strings.ToUpper(part), ".")
			reserved := base == "CON" || base == "NUL" || base == "PRN" || base == "AUX" || len(base) == 4 && (strings.HasPrefix(base, "COM") || strings.HasPrefix(base, "LPT")) && base[3] >= '1' && base[3] <= '9'
			if reserved || strings.ContainsAny(part, `<>:"\|?*`) || strings.ContainsFunc(part, unicode.IsControl) || strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") {
				out = append(out, name+": Windows can refuse this path.")
				break
			}
		}
	}
	return out
}

// openStagedCommitReview asks how to commit what is staged: who wrote it, how
// it is signed, and what Git checks first.
func (m *App) openStagedCommitReview(msg gitCommitWorkflowMsg) {
	if !m.gitRefTargetCurrent(msg.target) {
		return
	}
	model := ui.NewFormModel()
	subject, _, _ := strings.Cut(strings.TrimSpace(msg.request.Message), "\n")
	files := make([]string, 0, len(msg.review.Comparisons))
	for _, comparison := range msg.review.Comparisons {
		files = append(files, gitRefStashSubject(comparison.Path))
	}
	if n := len(files); n > gitQuestionFacts {
		files = append(files[:gitQuestionFacts-1], fmt.Sprintf("and %d more", n-gitQuestionFacts+1))
	}
	model.AddField(ui.ReadOnlyFieldState("message", "Message", gitRefStashSubject(subject), ""))
	model.AddField(ui.ReadOnlyFieldState("files", "Files", strings.Join(files, "\n"), ""))
	if len(msg.warnings) > 0 {
		model.AddField(ui.ReadOnlyFieldState("warnings", "Look at", strings.Join(msg.warnings, "\n"), ""))
	}
	author := ui.TextFieldState("author", "Author", msg.options.Author, "")
	author.Placeholder = "You, or Name <email>"
	model.AddField(author)
	model.AddField(ui.BoolFieldState("sign-off", "Sign off", msg.options.SignOff, ""))
	model.AddField(ui.BoolFieldState("hooks", "Run hooks", !msg.options.SkipHooks, ""))
	model.AddField(ui.SegmentedFieldState("signing", "Signature", []ui.FormOption{
		{ID: "", Label: "As in Git"}, {ID: "openpgp", Label: "OpenPGP"}, {ID: "ssh", Label: "SSH"},
	}, msg.options.SigningFormat, ""))
	key := ui.TextFieldState("key", "Signing key", msg.options.SigningKey, "")
	key.Placeholder = "The key in the Git settings"
	model.AddField(key)
	submit := "Commit"
	if msg.push {
		submit = "Commit and push"
	}
	m.openGitForm(gitFormSpec{title: "Commit " + gitCountNoun(len(msg.review.Comparisons), "staged file"), submit: submit, model: model, run: func(form *ui.FormModel) error {
		value := func(id string) string { return strings.TrimSpace(form.Field(id).Value.String()) }
		next := msg
		next.options = gitrepo.CommitOptions{Author: value("author"), SignOff: ui.BoolFieldValue(form.Field("sign-off")), SkipHooks: !ui.BoolFieldValue(form.Field("hooks")),
			SigningFormat: value("signing"), SigningKey: value("key")}
		if next.options.SigningKey != "" && next.options.SigningFormat == "" {
			return usertext.InputError("Choose OpenPGP or SSH for this signing key.")
		}
		if err := next.options.Validate(); err != nil {
			return err
		}
		m.runDetachedAsyncCmd(m.commitReviewedWithOptions(next))
		return nil
	}})
}
