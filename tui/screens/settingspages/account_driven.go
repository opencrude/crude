package settingspages

import (
	"strings"

	"crude/agent/provider"
	"crude/tui/ui"
	"crude/types/setting"
	"crude/types/usertext"
)

// Fields of an MCP client account.
const (
	fieldDrivenListen  = "account-mcp-listen"
	fieldDrivenURL     = "account-mcp-url"
	fieldDrivenFolder  = "account-mcp-folder"
	fieldDrivenNewKey  = "account-mcp-new-key"
	fieldDrivenAddress = "account-mcp-address"
)

// isDrivenConnection reports whether a connection is Crude's MCP server for
// an app that drives a Crude agent.
func isDrivenConnection(connection provider.Template) bool {
	return strings.EqualFold(connection.APIStandard, provider.DrivenProtocolID)
}

// drivenAccountForm is the account form of an MCP client. The app's model
// calls the agent's own tools, so the form has no model, request or retry
// settings: only where the server listens, the folder of new sessions, and
// the access key.
func (m *Model) drivenAccountForm(account provider.Account, connection provider.Template, label *ui.FieldState) *ui.FormModel {
	edit := m.accountEditor
	address, err := provider.ParseDrivenAddress(connection.ProviderURL)
	if err != nil {
		address = provider.DrivenAddress{Listen: provider.DefaultDrivenListen}
	}
	listen := ui.TextFieldState(fieldDrivenListen, "Listen address", address.Listen,
		"Crude's MCP server listens here. 127.0.0.1 is this computer only; use a Tailscale or local network address to reach it from another device.")
	listen.Validator = func(value ui.FieldValue) []string {
		if err := provider.ValidateDrivenListen(strings.TrimSpace(value.String())); err != nil {
			return []string{usertext.Reason(err)}
		}
		return nil
	}
	public := ui.TextFieldState(fieldDrivenURL, "Public address", address.PublicURL,
		"The address that the app opens, for example https://computer.tailnet.ts.net from Tailscale. Leave it empty to use the listen address.")
	public.Placeholder = "Optional"
	public.Validator = func(value ui.FieldValue) []string {
		text := strings.TrimSpace(value.String())
		if text == "" {
			return nil
		}
		if _, err := provider.ParseDrivenAddress(provider.DrivenAddress{Listen: provider.DefaultDrivenListen, PublicURL: text}.String()); err != nil {
			return []string{usertext.Reason(err)}
		}
		return nil
	}
	folder := ui.TextFieldState(fieldDrivenFolder, "Project folder", address.Folder,
		"New sessions of the app work in this folder. Leave it empty to use your home folder.")
	folder.Placeholder = "Optional"
	folder.Validator = func(value ui.FieldValue) []string {
		text := strings.TrimSpace(value.String())
		if text == "" {
			return nil
		}
		if _, err := provider.ParseDrivenAddress(provider.DrivenAddress{Listen: provider.DefaultDrivenListen, Folder: text}.String()); err != nil {
			return []string{usertext.Reason(err)}
		}
		return nil
	}
	fields := []*ui.FieldState{label, listen, public, folder}
	if !edit.isNew {
		fields = append(fields, ui.BoolFieldState(fieldDrivenNewKey, "New access key", edit.drivenKey != "",
			"Make a new key when you save. Crude shows the new MCP address once. Apps with the old address must connect again."))
	}
	shown := &ui.FieldState{ID: fieldDrivenAddress, Label: "MCP address", Type: ui.FieldText, ReadOnly: true,
		Value: ui.StringValue(drivenAddressText(address, account.APIKey))}
	shown.Description = "Add this address as an MCP server or connector in the app. Keep it secret: its key lets the app drive a Crude agent. An app that signs in can use the address without the key; Crude then asks you for this address one time."
	shown.DescriptionImportant = edit.isNew || edit.drivenKey != ""
	fields = append(fields, shown)
	if m.accountError != "" {
		fields = append(fields, &ui.FieldState{ID: "account-error", Label: "Status", Type: ui.FieldText, Value: ui.StringValue(m.accountError), ReadOnly: true, Errors: []string{m.accountError}})
	}
	if m.accountBusy {
		for _, field := range fields {
			field.Disabled = true
		}
	}
	return formModel(fields...)
}

// drivenAddressText is the MCP address to show for a key. A saved key stays
// hidden.
func drivenAddressText(address provider.DrivenAddress, key string) string {
	if key == "" || key == setting.StoredSecret {
		return "Hidden. Turn on New access key to get a new address."
	}
	return address.Endpoint(key)
}

// storeDrivenAccountForm keeps the edited server address and key in the
// draft.
func (m *Model) storeDrivenAccountForm(draft provider.Account, connection provider.Template) {
	edit := m.accountEditor
	address := provider.DrivenAddress{
		Listen:    strings.TrimSpace(m.value(catAccounts, fieldDrivenListen)),
		PublicURL: strings.TrimRight(strings.TrimSpace(m.value(catAccounts, fieldDrivenURL)), "/"),
		Folder:    strings.TrimSpace(m.value(catAccounts, fieldDrivenFolder)),
	}
	if address.Listen == "" {
		address.Listen = provider.DefaultDrivenListen
	}
	connection.ProviderURL = address.String()
	connection.AuthType = provider.AuthNone
	switch {
	case edit.isNew:
		draft.APIKey = edit.drivenKey
	case m.value(catAccounts, fieldDrivenNewKey) == "on":
		if edit.drivenKey == "" {
			if key, err := provider.NewDrivenKey(); err == nil {
				edit.drivenKey = key
			}
		}
		draft.APIKey = edit.drivenKey
	default:
		edit.drivenKey = ""
		if edit.original != nil {
			draft.APIKey = edit.original.APIKey
		}
	}
	draft.Connection, draft.OAuth = connection, nil
	edit.draft = draft
	if field := m.fieldAt(catAccounts, fieldDrivenAddress); field != nil {
		field.Value = ui.StringValue(drivenAddressText(address, draft.APIKey))
		field.DescriptionImportant = edit.isNew || edit.drivenKey != ""
	}
}

// newDrivenKey gives a new MCP client account draft its access key, so that
// the person can copy its MCP address before saving.
func (e *accountEdit) newDrivenKey() {
	if e == nil || !isDrivenConnection(e.draft.Connection) {
		return
	}
	if key, err := provider.NewDrivenKey(); err == nil {
		e.drivenKey, e.draft.APIKey = key, key
	}
}
