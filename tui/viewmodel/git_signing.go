package viewmodel

import (
	"context"
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/ui"
	"crude/workspace/gitrepo"
)

// readGitSigning edits only the repository configuration. A commit can still
// override these choices without changing them for the next commit.
func (m *App) readGitSigning(target gitRefTarget) tea.Cmd {
	return m.readGit("Could not read signing settings", target, func(ctx context.Context, refs shellport.GitRefActions) (func() tea.Cmd, error) {
		port, err := gitPort[shellport.GitSigning](refs)
		if err != nil {
			return nil, err
		}
		cfg, err := port.ReadSigningSettings(ctx)
		return func() tea.Cmd { m.openGitSigning(target, cfg); return nil }, err
	})
}

func (m *App) openGitSigning(target gitRefTarget, cfg gitrepo.SigningSettings) {
	apply := func(name, value string) error {
		edit := gitrepo.SigningEdit{Name: name, Value: value, Unset: value == ""}
		return m.runGitRefMutation(target, "Changed signing for this repository", func(ctx context.Context, refs shellport.GitRefActions) error {
			port, err := gitPort[shellport.GitSigning](refs)
			if err != nil {
				return err
			}
			return port.ApplySigningSettings(ctx, cfg.Token, []gitrepo.SigningEdit{edit})
		})
	}
	choice := func(name, label, value string, checked bool) ui.ContextMenuItem {
		return ui.ContextMenuItem{Label: label, Checked: checked, Action: func() {
			if err := apply(name, value); err != nil {
				m.gitRefused("Could not change signing", err)
			}
		}}
	}
	group := func(name, label string, current gitrepo.SigningValue, pairs ...string) ui.ContextMenuItem {
		inherited := current.Scope != "local"
		items := []ui.ContextMenuItem{choice(name, "Use Git defaults", "", inherited)}
		detail := current.Value
		for i := 0; i < len(pairs); i += 2 {
			active := strings.EqualFold(current.Value, pairs[i])
			if active {
				detail = pairs[i+1]
			}
			items = append(items, choice(name, pairs[i+1], pairs[i], !inherited && active))
		}
		if name == "user.signingkey" {
			items = append(items, ui.ContextMenuItem{Label: "Choose a key…", Action: func() {
				m.promptGitRefName(target, "Signing key", "Enter the key ID or the path to the public key.", current.Value, func(value string) error { return apply(name, strings.TrimSpace(value)) })
			}})
		}
		if detail == "" {
			detail = "Git default"
		} else if inherited {
			detail += " (inherited)"
		}
		row := ui.MenuGroup(label, items...)
		row.Detail = gitRefStashSubject(detail)
		return row
	}
	m.openGitMenu("Repository signing", []ui.ContextMenuItem{
		group("commit.gpgsign", "Sign commits", cfg.Commit, "true", "On", "false", "Off"),
		group("tag.gpgsign", "Sign tags", cfg.Tag, "true", "On", "false", "Off"),
		group("gpg.format", "Signature format", cfg.Format, "openpgp", "OpenPGP", "ssh", "SSH", "x509", "X.509"),
		group("user.signingkey", "Signing key", cfg.Key),
	})
}
