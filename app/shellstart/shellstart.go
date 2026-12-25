// Package shellstart holds the startup steps that every connected shell
// shares: on a console, hosted for a browser, or inside one.
package shellstart

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"

	"crude/agent/provider"
	"crude/core/coreprotocol"
	"crude/core/shellport/remote"
	startuptui "crude/tui/startup"
	"crude/types/setting"
	"crude/types/statuscenter"
	"crude/workspace/projectstore"
)

// Attach is the single startup chooser/attachment lifecycle.
// Private handovers never enter the ordinary repair chooser, including failures
// after a successful initial inspection. Callbacks are the existing I/O owners.
func Attach(ctx context.Context, root string, exact bool, intent coreprotocol.EntryIntent, selection coreprotocol.StartupSnapshot,
	choose func(context.Context, coreprotocol.StartupSnapshot) (startuptui.Selection, error),
	attach func(context.Context, string, coreprotocol.EntryIntent) (*remote.Workspace, error),
) (string, *remote.Workspace, []statuscenter.OperationIssue, error) {
	if exact && (selection.Root != root || selection.ChooseWorkspace || selection.PathError != "" || selection.ShowIntroduction) {
		return "", nil, nil, errors.New("handover destination is not ready; no alternative workspace or onboarding choice was selected")
	}
	issues := append([]statuscenter.OperationIssue(nil), selection.Issues...)
	for {
		entry := intent
		if !exact {
			entry.FileOnly = selection.FilePath != ""
		}
		if selection.ChooseWorkspace {
			selected, err := choose(ctx, selection)
			if err != nil {
				return "", nil, nil, fmt.Errorf("select project: %w", err)
			}
			if selected.Root == "" {
				return "", nil, nil, nil
			}
			root, issues = selected.Root, selected.Issues
			entry = coreprotocol.EntryIntent{Explicit: true}
		} else {
			root = selection.Root
		}
		ws, err := attach(ctx, root, entry)
		if err == nil {
			return root, ws, issues, nil
		}
		if exact {
			return "", nil, nil, fmt.Errorf("attach exact handover destination: %w", err)
		}
		// Ordinary launch keeps its repair navigation after disappearance or
		// initialization failure. It never discards an old attachment/draft.
		selection.Root, selection.PathError, selection.ShowIntroduction, selection.Issues = root, err.Error(), false, issues
		selection.ChooseWorkspace = true
	}
}

// OpenLast replaces the choice of a workspace with the one used last. When that
// one does not open, the choice comes back with the reason.
func OpenLast(selection *coreprotocol.StartupSnapshot) {
	if !selection.ChooseWorkspace || selection.ShowIntroduction || len(selection.Workspaces) == 0 {
		return
	}
	last := slices.MaxFunc(selection.Workspaces, func(a, b projectstore.Info) int { return cmp.Compare(a.LastAccessed, b.LastAccessed) })
	if last.LastAccessed > 0 && last.ProjectDir != "" {
		selection.Root, selection.ChooseWorkspace, selection.PathError = last.ProjectDir, false, ""
	}
}

// ProviderPresets lists the built-in providers for the account forms.
func ProviderPresets() []setting.ProviderPreset {
	out := make([]setting.ProviderPreset, 0, len(provider.PresetList()))
	for _, p := range provider.PresetList() {
		out = append(out, setting.ProviderPreset{
			ID: p.ID, Name: p.Name, HelpText: p.HelpText,
			BaseURL: p.BaseURL, StandardID: p.StandardID,
		})
	}
	return out
}
