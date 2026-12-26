package settingspages

import (
	"slices"
	"strings"

	"crude/agent/provider"
	"crude/tui/ui"
	"crude/types/setting"
	"crude/types/usertext"
)

// AccountRequest is an account change that an agent asks the user to make.
// It holds no credential: only the user enters keys, signs in and confirms.
type AccountRequest struct {
	Action      string // "add", "edit" or "remove"
	ID          string
	Connection  string // connection type to add; empty lets the user choose
	Name        string
	URL         string
	APIStandard string
}

// OpenAccountRequest opens the account editor, or the removal question, for r
// on this Accounts page. It saves nothing.
func (s *WorkspaceSettingsSurface) OpenAccountRequest(r AccountRequest) (ui.EventResult, error) {
	if !s.accountsOpen() {
		return ui.EventResult{}, usertext.InputError("Accounts did not open.")
	}
	if s.model.accountBusy {
		return ui.EventResult{}, usertext.InputError("Crude is saving an account. Try again in a moment.")
	}
	if s.unfinishedEditor() != "" {
		return ui.EventResult{}, usertext.InputError("The user has an unfinished account editor. Ask them to save or close it first.")
	}
	if err := s.checkAccountRequest(r); err != nil {
		return ui.EventResult{}, err
	}
	if s.model.accountEditor != nil {
		s.model.cancelAccountEdit()
		s.refreshForm()
	}
	if r.Action != "add" {
		s.model.selectAccount(r.ID)
		s.accounts.syncRows()
		s.syncAccountControls()
	}
	if r.Action == "remove" {
		return s.requestPrompt(PromptMsg{Kind: PromptRemoveAccount, ID: r.ID, Label: setting.AccountName(s.model.accounts, r.ID), Requested: true}), nil
	}
	result := s.openAccountEditor(r.Action == "add", r.Connection)
	edit := s.model.accountEditor
	if edit == nil {
		return result, usertext.InputError("Crude could not open the account editor.")
	}
	edit.requested = true
	if r.Name != "" {
		edit.draft.Label = r.Name
	}
	if r.URL != "" {
		edit.draft.Connection.ProviderURL = r.URL
	}
	if r.APIStandard != "" {
		edit.draft.Connection.APIStandard = r.APIStandard
	}
	s.model.rebuildAccountsForm()
	s.refreshForm()
	s.focusAccountStart()
	result.Invalidate |= ui.InvalidateLayout | ui.InvalidatePaint | ui.InvalidateFocus
	return result, nil
}

// checkAccountRequest refuses a request that could send a saved or a typed
// key to a server that the user did not choose.
func (s *WorkspaceSettingsSurface) checkAccountRequest(r AccountRequest) error {
	switch r.Action {
	case "edit", "remove":
		if _, ok := s.model.accounts[r.ID]; !ok {
			return usertext.InputError("No account has this ID. Get IDs from accounts.list.")
		}
		if r.Connection != "" || r.URL != "" || r.APIStandard != "" {
			return usertext.InputError("The server and sign-in of a saved account change only by the user. Open the account and tell them what to change.")
		}
		if r.Action == "remove" && r.Name != "" {
			return usertext.InputError("A removal takes only the account ID.")
		}
	case "add":
		if r.ID != "" {
			return usertext.InputError("A new account gets its own ID. Omit id.")
		}
		var seed provider.Template
		if r.Connection != "" {
			var ok bool
			if seed, ok = provider.DefaultTemplates()[r.Connection]; !ok {
				return usertext.InputError("Unknown connection type. Get types from accounts.list.")
			}
		}
		// Only a Custom or keyless server shows its address at the top of the
		// editor. A hidden address change could send the user's key elsewhere.
		visible := r.Connection == "custom" || r.Connection != "" && seed.AuthType == provider.AuthNone && !isAgentConnection(seed) && !isDrivenConnection(seed)
		if r.URL != "" {
			if !visible {
				return usertext.InputError("Only a custom or keyless connection takes a server address. Use connection custom.")
			}
			if err := provider.ValidateProviderURL(r.URL); err != nil {
				return usertext.InputError(usertext.Reason(err))
			}
		}
		if r.APIStandard != "" {
			if r.Connection != "custom" || !slices.ContainsFunc(standardOptions(nil), func(o ui.FormOption) bool { return o.ID == r.APIStandard }) {
				return usertext.InputError("api_standard applies to a custom connection, with a value that the editor offers.")
			}
		}
	default:
		return usertext.InputError("Use action add, edit or remove.")
	}
	if r.Name != strings.TrimSpace(r.Name) || len(r.Name) > 80 || strings.ContainsAny(r.Name, "\r\n\t") {
		return usertext.InputError("Use a short account name on one line.")
	}
	return nil
}
