package viewmodel

import (
	"bytes"
	"path"
	"strings"
	"unicode"

	"crude/workspace/gitrepo"

	"crude/tui/ui"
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
			out = append(out, name+": large file. Consider Git LFS.")
		}
		if !c.Binary && bytes.Contains(c.After, []byte("\r\n")) {
			out = append(out, name+": staged text contains CRLF line endings.")
		}
		if !c.Binary && bytes.Count(c.After, []byte("TODO")) > bytes.Count(c.Before, []byte("TODO")) {
			out = append(out, name+": staged text contains an additional TODO.")
		}
		for part := range strings.SplitSeq(c.Path, "/") {
			base, _, _ := strings.Cut(strings.ToUpper(part), ".")
			reserved := base == "CON" || base == "NUL" || base == "PRN" || base == "AUX" || len(base) == 4 && (strings.HasPrefix(base, "COM") || strings.HasPrefix(base, "LPT")) && base[3] >= '1' && base[3] <= '9'
			if reserved || strings.ContainsAny(part, `<>:"\|?*`) || strings.ContainsFunc(part, unicode.IsControl) || strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") {
				out = append(out, name+": this path may not work on Windows.")
				break
			}
		}
	}
	return out
}

func (m *App) openStagedCommitReview(msg gitCommitWorkflowMsg) {
	if !m.gitRefTargetCurrent(msg.target) {
		return
	}
	label, detail := "Commit staged changes", ""
	if msg.push {
		label, detail = "Commit and review Push", "Push requires a separate review."
	}
	items := []ui.ContextMenuItem{{Label: msg.target.root, Disabled: true}}
	for line := range strings.SplitSeq(msg.request.Message, "\n") {
		if line != "" {
			items = append(items, ui.ContextMenuItem{Label: gitRefStashSubject(line), Disabled: true})
		}
	}
	for _, comp := range msg.review.Comparisons {
		items = append(items, ui.ContextMenuItem{Label: gitRefStashSubject(comp.Path), FilePath: comp.Path, Disabled: true})
	}
	for _, warning := range msg.warnings {
		items = append(items, ui.ContextMenuItem{Label: warning, Disabled: true})
	}
	author := msg.options.Author
	if author == "" {
		author = "Git default"
	}
	items = append(items, ui.ContextMenuItem{Label: "Author…", Detail: author, Action: func() {
		m.openTextPrompt(ui.TextPromptGeneric, "Commit author", "Enter Name <email>. Leave it empty to use Git defaults.", msg.options.Author, func(input string) error {
			next := msg
			next.options.Author = strings.TrimSpace(input)
			if err := next.options.Validate(); err != nil {
				return err
			}
			m.openStagedCommitReview(next)
			return nil
		})
	}})
	choice := func(label string, on bool, change func(*gitrepo.CommitOptions)) {
		prefix := "[ ] "
		if on {
			prefix = "[x] "
		}
		items = append(items, ui.ContextMenuItem{Label: prefix + label, Action: func() { next := msg; change(&next.options); m.openStagedCommitReview(next) }})
	}
	choice("Sign off", msg.options.SignOff, func(o *gitrepo.CommitOptions) { o.SignOff = !o.SignOff })
	choice("Run Git verification hooks", !msg.options.SkipHooks, func(o *gitrepo.CommitOptions) { o.SkipHooks = !o.SkipHooks })
	signing := "Git defaults"
	if msg.options.SigningFormat != "" {
		signing = msg.options.SigningFormat
	}
	items = append(items, ui.ContextMenuItem{Label: "Signing…", Detail: signing, Action: func() {
		var methods []ui.ContextMenuItem
		for _, method := range []struct{ name, value string }{{"Git defaults", ""}, {"OpenPGP", "openpgp"}, {"SSH", "ssh"}} {
			methods = append(methods, ui.ContextMenuItem{Label: method.name, Action: func() {
				next := msg
				next.options.SigningFormat = method.value
				next.options.SigningKey = ""
				m.openStagedCommitReview(next)
			}})
		}
		m.openGitPushMenu("Sign this commit", methods)
	}})
	if msg.options.SigningFormat != "" {
		items = append(items, ui.ContextMenuItem{Label: "Signing key…", Detail: msg.options.SigningKey, Action: func() {
			m.openTextPrompt(ui.TextPromptGeneric, "Signing key", "Enter a key ID or path. Leave it empty to use the configured key.", msg.options.SigningKey, func(v string) error {
				next := msg
				next.options.SigningKey = strings.TrimSpace(v)
				if err := next.options.Validate(); err != nil {
					return err
				}
				m.openStagedCommitReview(next)
				return nil
			})
		}})
	}
	items = append(items, ui.ContextMenuItem{Label: label, Detail: detail, Action: func() { m.runDetachedAsyncCmd(m.commitReviewedWithOptions(msg)) }})
	m.openGitPushMenu("Review staged commit: "+path.Base(strings.ReplaceAll(msg.target.root, `\`, "/")), items)
}
