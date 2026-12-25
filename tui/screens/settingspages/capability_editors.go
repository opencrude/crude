package settingspages

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"crude/tui/ui"
	captypes "crude/types/capability"
	"crude/types/setting"
)

// beginEdit opens an editor over the open item, or over the collection for
// something new. Its values apply when the person chooses Save.
func (c *capabilityCatalog) beginEdit(operation string) ui.EventResult {
	if c.dirty() {
		return c.owner.requestPrompt(PromptMsg{Kind: PromptDiscardEditor})
	}
	existing := operation == "edit" || operation == "make-local-copy"
	if existing && c.id == "" {
		return c.changed()
	}
	if existing && !c.detail && c.kind != kindSource {
		c.openItem(c.id, pageOverview)
	}
	c.saveListState()
	if !existing {
		c.id, c.detail = "", false
	}
	c.edit = operation
	c.openEditor(c.editorFields())
	return c.changed()
}

func (c *capabilityCatalog) openEditor(fields []*ui.FieldState) {
	c.facts = nil
	c.setMessage("", ui.ColorMuted)
	c.model.capabilityDraft = formModel(fields...)
	c.form.SetForm(editorView(c.model.capabilityDraft), "", "")
	c.form.Scroll().ScrollTo(0)
	c.form.FocusFirst()
	c.baseline = formDraftBytes(c.model.capabilityDraft)
	c.owner.focusID(c.form.ID())
	c.actions()
}

func (c *capabilityCatalog) editTitle() string {
	switch c.edit {
	case "grant":
		return c.tool.OriginalName
	case "make-local-copy":
		return "Make a copy"
	case "add-local":
		return "Add a folder"
	case "create-skill":
		return "Create skill"
	case "import":
		return "Import servers"
	case "add":
		return mapState(c.kind == kindSource, "Add source", "Add server")
	case webRouteEditor:
		return "Search method"
	}
	if c.kind == captypes.KindSkill {
		return "Folder"
	}
	return mapState(c.builtin(c.id), "Provider keys", "Connection")
}

func (c *capabilityCatalog) editorActions() []ui.ActionBarButton {
	cancel := capabilityButton("Cancel", "back")
	label := "Save"
	switch c.edit {
	case "add":
		label = c.editTitle()
	case "import":
		label = "Import"
	case "add-local":
		label = "Add skill"
	case "create-skill", "make-local-copy":
		label = c.editTitle()
	case webRouteEditor:
		if c.model.capabilityScope() == captypes.ScopeWorkspace {
			return []ui.ActionBarButton{cancel}
		}
		return []ui.ActionBarButton{primaryButton(label, "save"), capabilityButton("Test", "test-route"), cancel}
	}
	buttons := []ui.ActionBarButton{primaryButton(label, "save")}
	if c.kind == captypes.KindMCP && (c.edit == "add" || c.edit == "edit" && !c.builtin(c.id)) {
		buttons = append(buttons, capabilityButton("Test", "test"))
	}
	buttons = append(buttons, cancel)
	if c.kind == kindSource && c.edit == "edit" {
		buttons = append(buttons, c.removeButton()...)
	}
	return buttons
}

func required(fields ...*ui.FieldState) []*ui.FieldState {
	for _, field := range fields {
		field.Required = true
	}
	return fields
}

func (c *capabilityCatalog) editorFields() []*ui.FieldState {
	m := c.model
	use := ui.SegmentedFieldState("mode", "Use", skillUse, "automatic", skillUseHelp)
	switch {
	case c.edit == "import":
		field := ui.TextAreaFieldState("import", "Servers", "", "Paste the mcpServers part of the other app's settings. Write a secret as ${NAME}.")
		field.Rows = 10
		return required(field)
	case c.edit == "make-local-copy":
		name := c.model.capabilities.Skills[c.id].Name
		return required(
			ui.TextFieldState("name", "Name", name+"-copy", "Lowercase letters, numbers and hyphens."),
			ui.TextFieldState("path", "Folder", "skills", "Crude creates the copy in this folder. A short path starts in the workspace."))
	case c.edit == "create-skill":
		return append(required(
			ui.TextFieldState("name", "Name", "", "Lowercase letters, numbers and hyphens."),
			ui.TextAreaFieldState("description", "What it does", "", "An agent reads this to decide when to use the skill."),
			ui.TextFieldState("path", "Folder", "skills", "Crude creates the skill in this folder. A short path starts in the workspace.")), use)
	case c.edit == "add-local":
		return append(required(ui.TextFieldState("path", "Folder", "", "The folder that contains SKILL.md.")), use)
	case c.kind == captypes.KindSkill:
		return required(ui.TextFieldState("path", "Folder", m.capabilities.Skills[c.id].Path, "The folder that contains SKILL.md."))
	case c.kind == kindSource:
		return sourceFields(m.capabilities.Sources[c.id], c.edit == "add")
	}
	value := captypes.Clone(m.capabilities).Connections[c.id]
	c.draftOriginal = captypes.Action{Kind: c.kind, ID: c.id, Connection: &value}
	if value.IsBuiltin() {
		return builtinConnectionFields(value, m.capabilitySnapshot.StoredSecrets)
	}
	return mcpConnectionFields(value, c.edit == "add")
}

func sourceFields(value captypes.SourceConfig, adding bool) []*ui.FieldState {
	kinds := []ui.FormOption{{ID: "local", Label: "Folder"}, {ID: "repository", Label: "Repository"}, {ID: "registry", Label: "Servers"}, {ID: "skill-registry", Label: "Skills"}}
	fields := []*ui.FieldState{
		ui.BoolFieldState("use", "Use this source", !value.Disabled, "Skills and MCP search a source that is on."),
		ui.TextFieldState("name", "Name", value.Name, "How this source appears to you."),
		ui.SegmentedFieldState("kind", "Type", kinds, mapDefault(value.Kind, "local"), "A folder here, a GitHub repository, or an online list of servers or skills."),
		ui.TextFieldState("location", "Address", value.Location, "The folder, the repository or the web address of the list."),
		ui.TextFieldState("revision", "Commit", value.Revision, "The full ID of the commit to use. It keeps the files the same."),
		ui.BoolFieldState("trusted", "Allow installs", value.Trusted, "Allow installs only from a source that you trust. You still review each one."),
		advancedSettings("Show optional source settings."),
		ui.TextFieldState("digest", "Checksum", value.Digest, "The SHA-256 of the files, when the source gives one."),
	}
	fields[1].Required, fields[3].Required, fields[4].Required = true, true, true
	return append(fields, identityField(value.ID, adding))
}

// identityField is the name that Crude uses inside. A new item gets it from
// its name, so few people need it.
func identityField(id string, adding bool) *ui.FieldState {
	field := ui.TextFieldState("id", "ID", id, "Tool names start with it. You cannot change it later. Blank uses the name.")
	if !adding {
		field.ReadOnly = true
		field.Description = "Tool names and settings use this ID. You cannot change it."
	}
	return field
}

// editorView keeps every input in one draft. Only the fields that fit the
// chosen type take part in navigation, validation and saving.
func editorView(draft *ui.FormModel) *ui.FormModel {
	value := func(id string) string {
		if field := draft.Field(id); field != nil {
			return field.Value.String()
		}
		return ""
	}
	hidden := func(id string) bool {
		switch id {
		case "url", "headers", "auth":
			return value("transport") == "stdio"
		case "command", "directory", "args", "environment", "launch":
			return value("transport") != "stdio"
		case "oauth-client", "oauth-issuer", "oauth-secret-ref", "oauth-scopes":
			return value("transport") == "stdio" || value("auth") == captypes.AuthNone
		case "oauth-metadata":
			return value("transport") == "stdio" || value("auth") != captypes.AuthBrowser
		case "identity-token":
			return value("transport") == "stdio" || value("auth") != captypes.AuthWorkload && value("auth") != captypes.AuthCompany
		case "identity-issuer", "identity-client", "identity-secret":
			return value("transport") == "stdio" || value("auth") != captypes.AuthCompany
		case "revision":
			return value("kind") != "repository"
		case "grant-scope":
			return value("grant-effect") == ""
		}
		return false
	}
	// Sign-in in the browser rarely needs a value. The other ways cannot work
	// without theirs, so these come before Advanced.
	needed := func(id string) bool {
		switch id {
		case "oauth-client", "oauth-issuer", "oauth-secret-ref", "identity-token", "identity-issuer", "identity-client", "identity-secret":
			return value("auth") != captypes.AuthBrowser
		}
		return false
	}
	var fields, first []*ui.FieldState
	advanced := -1
	for _, field := range draft.Fields() {
		switch {
		case hidden(field.ID):
		case advanced >= 0 && needed(field.ID):
			first = append(first, field)
		default:
			if field.ID == "advanced" {
				advanced = len(fields)
			}
			fields = append(fields, field)
		}
	}
	if len(first) > 0 {
		fields = slices.Insert(fields, advanced, first...)
	}
	if len(fields) == len(draft.Fields()) && draft.Field("transport") == nil && draft.Field("kind") == nil && draft.Field("grant-effect") == nil {
		return draft
	}
	return draft.View(fields...)
}

// storedArguments reports program arguments that the core keeps. A shell
// receives a marker in their place because they can hold secrets.
func storedArguments(args []string) bool { return slices.Equal(args, []string{setting.StoredSecret}) }

// mcpConnectionFields asks for a server in the order people think about it:
// its name, where it runs, how to reach or start it, and its values. What few
// servers need is under Advanced.
func mcpConnectionFields(value captypes.ConnectionConfig, adding bool) []*ui.FieldState {
	table := func(id, label, add string, entries map[string]string, description string, captions ...string) *ui.FieldState {
		field := ui.KeyValuesFieldState(id, label, formatEnvironment(entries), description)
		field.Placeholder, field.Columns = add, captions
		// A connected shell receives names only; values stay in the core.
		field.StoredValue = setting.StoredSecret
		return field
	}
	argsHelp, argsText := "What to pass to the program. Put quotes around a value with spaces.", joinShellWords(value.Args)
	if storedArguments(value.Args) {
		argsHelp, argsText = "Leave it blank to keep the saved arguments. Enter - to remove them.", ""
	}
	args := ui.TextFieldState("args", "Arguments", argsText, argsHelp)
	if storedArguments(value.Args) {
		args.Placeholder = "Saved"
	}
	args.Validator = func(field ui.FieldValue) []string {
		if _, err := splitShellWords(field.String()); err != nil {
			return []string{sentence(err.Error())}
		}
		return nil
	}
	runs := []ui.FormOption{{ID: "http", Label: "Online"}, {ID: "stdio", Label: "This computer"}}
	if value.Transport == captypes.TransportSSE {
		runs = slices.Insert(runs, 1, ui.FormOption{ID: captypes.TransportSSE, Label: "Online, older"})
	}
	environmentHelp := "Values that the program reads. Put a secret in Secrets instead."
	if len(value.RequiredEnv) > 0 {
		environmentHelp = "This program needs " + strings.Join(value.RequiredEnv, ", ") + ". Put a secret in Secrets instead."
	}
	clientSecret := ui.PasswordFieldState("oauth-secret-ref", "Client secret", "", "Enter secret:NAME. It can be a private key. Blank keeps it and - removes it.")
	if value.CredentialRef != "" {
		clientSecret.Placeholder = "Stored"
	}
	fields := []*ui.FieldState{
		ui.TextFieldState("name", "Name", value.Name, "How this server appears to you and your agents."),
		ui.SegmentedFieldState("transport", "Runs on", runs, mapDefault(value.Transport, "http"), "Online has a web address. This computer runs a program."),
		ui.TextFieldState("url", "Address", value.URL, "The web address of the server. It starts with https."),
		ui.SelectFieldState("auth", "Sign-in", mapDefault(value.Auth, captypes.AuthNone), []ui.FormOption{
			{ID: captypes.AuthNone, Label: "Not needed"}, {ID: captypes.AuthBrowser, Label: "In the browser"}, {ID: captypes.AuthCompany, Label: "Through your company"},
			{ID: captypes.AuthService, Label: "With a service key"}, {ID: captypes.AuthWorkload, Label: "With a workload identity"},
		}, "Choose In the browser if the server asks you to sign in."),
		ui.TextFieldState("command", "Program", value.Command, "A program name such as npx, or a full path."),
		args,
		ui.BoolFieldState("launch", "Allow it to run", value.LaunchApproved, "It runs with your permissions. Allow only a program that you trust."),
		table("environment", "Values", "Add value", value.Environment, environmentHelp, "Name", "Value"),
		table("headers", "Headers", "Add header", value.Headers, "Extra headers for each request. Put a token in Secrets instead.", "Header", "Value"),
		table("secrets", "Secrets", "Add secret", value.SecretRefs, "For each value or header, enter secret:NAME or env:NAME.", "Name", "Stored as"),
		advancedSettings("Show optional connection settings."),
		ui.TextFieldState("directory", "Start in", value.Directory, "The folder where the program starts. Blank is the workspace."),
		capabilityIntField("timeout", "Give up after", "seconds", int64(value.TimeoutSeconds), 0, 3600, "0 uses the default. A program then has no time limit to start."),
		ui.TextFieldState("oauth-client", "Client ID", value.OAuthClientID, "Only if the server gave you one."),
		clientSecret,
		ui.TextFieldState("oauth-issuer", "Issuer address", value.OAuthIssuer, "The sign-in server that gave you the client ID."),
		ui.TextFieldState("identity-issuer", "Company address", value.IdentityIssuer, "The web address of your company's sign-in."),
		ui.TextFieldState("identity-client", "Company client ID", value.IdentityClientID, "The ID that your company gave Crude."),
		ui.TextFieldState("identity-secret", "Company secret", value.IdentitySecret, "Enter secret:NAME. Only if your company gave Crude one."),
		ui.TextFieldState("identity-token", "Identity token", value.IdentityToken, "Enter secret:NAME, env:NAME or file:PATH. Your company sign-in works without it."),
		ui.TextFieldState("oauth-metadata", "Metadata address", value.OAuthMetadataURL, "A public web address that describes this app."),
		ui.TextFieldState("oauth-scopes", "Permissions", strings.Join(value.OAuthScopes, " "), "What to ask for at sign-in, with spaces between them."),
		identityField(value.ID, adding),
	}
	for _, field := range fields {
		if slices.Contains([]string{"name", "url", "command"}, field.ID) {
			field.Required = true
		}
	}
	return fields
}

// builtinConnectionFields asks for the optional keys of a built-in server.
// Values are write-only: a stored key stays until it is replaced or removed.
func builtinConnectionFields(value captypes.ConnectionConfig, stored []string) []*ui.FieldState {
	descriptor, _ := captypes.Builtin(value.Command)
	var fields []*ui.FieldState
	for _, secret := range descriptor.Secrets {
		field := ui.PasswordFieldState("secret/"+secret.Name, secret.Label, "", secret.Description)
		field.Placeholder = mapState(slices.Contains(stored, secret.Name), "Stored. Enter - to remove it.", "Not set")
		fields = append(fields, field)
	}
	return fields
}

// builtinSecretsAction turns the keys typed into a built-in's form into one
// write-only secret update.
func builtinSecretsAction(request captypes.Action, form *ui.FormModel) (captypes.Action, error) {
	updates := make(map[string]string)
	for _, field := range form.Fields() {
		name, ok := strings.CutPrefix(field.ID, "secret/")
		if !ok {
			continue
		}
		switch value := strings.TrimSpace(field.Value.String()); value {
		case "":
		case "-":
			updates[name] = ""
		default:
			updates[name] = value
		}
	}
	if len(updates) == 0 {
		return request, errors.New("enter a key, or - to remove a stored one")
	}
	request.Operation, request.Arguments = "set-secrets", updates
	return request, nil
}

func (c *capabilityCatalog) saveDraft(test bool) ui.EventResult {
	if c.edit == "" {
		return c.changed()
	}
	if !test && (c.edit == "edit" || c.edit == "grant") && !c.dirty() {
		return c.back()
	}
	request, err := c.draftAction()
	if err != nil {
		c.setMessage(sentence(err.Error()), ui.ColorWarning)
		c.form.RevealHiddenError()
		for _, field := range c.form.FieldStates() {
			if field.HasErrors() {
				c.form.FocusField(field.ID)
				c.owner.focusID(c.form.ID())
				break
			}
		}
		return c.changed()
	}
	if test {
		request.Operation = "test"
	}
	return c.submit(request)
}

// capabilityID makes an ID from a name: "My Docs" is "my-docs".
func capabilityID(name string) string {
	id := strings.Join(strings.FieldsFunc(strings.ToLower(name), func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '_'
	}), "-")
	return id[:min(len(id), 64)]
}

// draftAction reads the editor into one request. It checks only what the
// person must still correct; the core validates the request again.
func (c *capabilityCatalog) draftAction() (captypes.Action, error) {
	request := captypes.Action{Kind: c.kind, ID: c.id}
	if c.model.capabilityDraft == nil {
		return request, errors.New("open an editor first")
	}
	form := editorView(c.model.capabilityDraft)
	form.ValidateAll()
	if form.AnyErrors() {
		return request, errors.New("correct the marked fields first")
	}
	value := func(id string) string {
		if field := form.Field(id); field != nil {
			return strings.TrimSpace(field.Value.String())
		}
		return ""
	}
	switch {
	case c.edit == "grant":
		return c.grantAction()
	case c.edit == "import":
		request.Operation, request.Content = "import", value("import")
		return request, nil
	case c.edit == webRouteEditor:
		if c.model.capabilityScope() != captypes.ScopeApplication {
			return request, errors.New("change search methods in Application Settings")
		}
		route, err := c.webRouteDraft()
		if err != nil {
			return request, err
		}
		return c.webRouteAction(captypes.SaveWebSearchRoute, route), nil
	case c.kind == captypes.KindSkill:
		return c.skillDraft(request, value)
	case c.kind == kindSource:
		return c.sourceDraft(request, form, value)
	case c.builtin(c.id):
		return builtinSecretsAction(request, form)
	}
	return c.connectionDraft(request, form, value)
}

func (c *capabilityCatalog) skillDraft(request captypes.Action, value func(string) string) (captypes.Action, error) {
	request.Operation = c.edit
	skill := captypes.SkillConfig{Path: value("path"), Mode: mapDefault(value("mode"), "automatic")}
	switch c.edit {
	case "edit":
		skill = c.model.capabilities.Skills[c.id]
		skill.Path = value("path")
		request.Operation = "save-skill"
	case "create-skill", "make-local-copy":
		skill.Name = value("name")
		skill.ID = "local:" + skill.Name
		if _, exists := c.model.capabilities.Skills[skill.ID]; exists {
			return request, fmt.Errorf("you already have a skill with the name %s", skill.Name)
		}
		// The folder of a skill has its name.
		skill.Path = skillFolder(skill.Path, skill.Name)
		request.Content = value("description")
		if c.edit == "create-skill" {
			request.ID = skill.ID
		}
	}
	skill.Disabled = skill.Disabled || skill.Mode == "disabled"
	request.Skill = &skill
	return request, nil
}

// newID is the ID of something new. It never replaces what is there.
func (c *capabilityCatalog) newID(typed, name, noun string, exists func(string) bool) (string, error) {
	id := mapDefault(typed, capabilityID(name))
	switch {
	case id == "":
		return "", fmt.Errorf("enter an ID for this %s under Advanced", noun)
	case exists(id):
		return "", fmt.Errorf("another %s has the ID %s. Enter a different ID under Advanced", noun, id)
	}
	return id, nil
}

func (c *capabilityCatalog) sourceDraft(request captypes.Action, form *ui.FormModel, value func(string) string) (captypes.Action, error) {
	source := c.model.capabilities.Sources[c.id]
	if c.edit == "add" {
		id, err := c.newID(value("id"), value("name"), "source", func(id string) bool { _, ok := c.model.capabilities.Sources[id]; return ok })
		if err != nil {
			return request, err
		}
		source.ID = id
	}
	source.Name, source.Kind, source.Location = value("name"), value("kind"), value("location")
	source.Revision, source.Digest = value("revision"), value("digest")
	source.Trusted, source.Disabled = ui.BoolFieldValue(form.Field("trusted")), !ui.BoolFieldValue(form.Field("use"))
	request.Operation, request.ID, request.Source = "save-source", source.ID, &source
	return request, nil
}

func (c *capabilityCatalog) connectionDraft(request captypes.Action, form *ui.FormModel, value func(string) string) (captypes.Action, error) {
	connection := captypes.Clone(c.model.capabilities).Connections[c.id]
	if original := c.draftOriginal.Connection; original != nil {
		connection = captypes.Clone(captypes.Settings{Connections: map[string]captypes.ConnectionConfig{c.id: *original}}).Connections[c.id]
	}
	before := connection
	if c.edit == "add" {
		id, err := c.newID(value("id"), value("name"), "server", func(id string) bool { _, ok := c.model.capabilities.Connections[id]; return ok })
		if err != nil {
			return request, err
		}
		connection.ID = id
	}
	connection.Name, connection.Transport, connection.URL, connection.Command, connection.Directory = value("name"), value("transport"), value("url"), value("command"), value("directory")
	connection.Auth, connection.OAuthClientID, connection.OAuthIssuer, connection.OAuthMetadataURL = value("auth"), value("oauth-client"), value("oauth-issuer"), value("oauth-metadata")
	connection.IdentityToken, connection.IdentityIssuer = value("identity-token"), value("identity-issuer")
	connection.IdentityClientID, connection.IdentitySecret = value("identity-client"), value("identity-secret")
	switch reference := value("oauth-secret-ref"); reference {
	case "":
		if before.CredentialRef != "" && (before.OAuthClientID != connection.OAuthClientID || before.OAuthIssuer != connection.OAuthIssuer) && connection.SignsIn() {
			return request, errors.New("enter the client secret again, or enter - to remove it")
		}
	case "-":
		connection.CredentialRef = ""
	default:
		connection.CredentialRef = reference
	}
	connection.LaunchApproved = ui.BoolFieldValue(form.Field("launch"))
	connection.TimeoutSeconds, _ = strconv.Atoi(value("timeout"))
	connection.OAuthScopes = splitList(value("oauth-scopes"))
	if connection.Transport == "stdio" {
		connection.Auth = captypes.AuthNone
	}
	if connection.Auth == captypes.AuthNone {
		connection.OAuthClientID, connection.OAuthIssuer, connection.OAuthMetadataURL, connection.CredentialRef = "", "", "", ""
		connection.OAuthScopes = nil
	}
	if connection.Auth != captypes.AuthBrowser {
		connection.OAuthMetadataURL = ""
	}
	if connection.Auth != captypes.AuthCompany {
		connection.IdentityIssuer, connection.IdentityClientID, connection.IdentitySecret = "", "", ""
		if connection.Auth != captypes.AuthWorkload {
			connection.IdentityToken = ""
		}
	}
	switch typed := value("args"); {
	case typed == "" && storedArguments(before.Args) && connection.Transport == "stdio":
		connection.Args = before.Args
	case typed == "-" && storedArguments(before.Args):
		connection.Args = nil
	default:
		args, err := splitShellWords(typed)
		if err != nil {
			return request, fmt.Errorf("arguments: %w", err)
		}
		connection.Args = args
	}
	connection.Environment = parseEnvironment(value("environment"))
	connection.Headers = parseEnvironment(value("headers"))
	connection.SecretRefs = parseEnvironment(value("secrets"))
	request.Operation, request.ID, request.Connection = "save-connection", connection.ID, &connection
	return request, nil
}

// ---- One tool -------------------------------------------------------------

// beginGrant opens a tool of the open server: its switch, what it can do and
// what it asks for.
func (c *capabilityCatalog) beginGrant(tool captypes.Tool) ui.EventResult {
	if tool.Fingerprint == "" {
		c.setMessage("Connect this server first. Crude has not seen this tool yet.", ui.ColorWarning)
		return c.changed()
	}
	c.saveListState()
	connection := captypes.Clone(c.model.capabilities).Connections[c.id]
	grant := connection.Grants[tool.OriginalName]
	c.edit, c.tool = "grant", tool
	c.draftOriginal = captypes.Action{Kind: captypes.KindMCP, ID: c.id, Connection: &connection}
	fields := []*ui.FieldState{ui.BoolFieldState("grant-enabled", "Use this tool", !grant.Disabled, "Agents can call a tool that is on.")}
	if !connection.IsBuiltin() {
		fields = append(fields,
			ui.SelectFieldState("grant-effect", "It can", string(grant.Effect), toolEffects, "An agent with limited access can use a tool only after you set this."),
			ui.TextFieldState("grant-scope", "It works on", grant.Scope, "Name what the tool reaches, for example issues of one project. The server is not limited by it."))
		fields[2].Required = true
	}
	fields = append(fields, fact("grant-about", "What it does", tool.Description)...)
	fields = append(fields, fact("grant-inputs", "Asks for", toolInputs(tool.InputSchema))...)
	fields = append(fields, advancedSettings("Show the exact definition of this tool."))
	fields = append(fields, fact("grant-name", "Full name", tool.Name)...)
	fields = append(fields, fact("grant-fingerprint", "Fingerprint", tool.Fingerprint)...)
	fields = append(fields, fact("grant-schema", "Definition", indentedJSON(tool.InputSchema))...)
	c.openEditor(fields)
	return c.changed()
}

func indentedJSON(raw json.RawMessage) string {
	var value any
	if json.Unmarshal(raw, &value) != nil {
		return boundedCapabilityText(string(raw))
	}
	text, _ := json.MarshalIndent(value, "", "  ")
	return boundedCapabilityText(string(text))
}

// toolInputs lists the inputs of a tool, one on each line, required ones
// first.
func toolInputs(schema json.RawMessage) string {
	var object struct {
		Properties map[string]struct {
			Description string `json:"description"`
		} `json:"properties"`
		Required []string `json:"required"`
	}
	if json.Unmarshal(schema, &object) != nil {
		return ""
	}
	names := make([]string, 0, len(object.Properties))
	for name := range object.Properties {
		names = append(names, name)
	}
	slices.SortFunc(names, func(a, b string) int {
		if first, second := slices.Contains(object.Required, a), slices.Contains(object.Required, b); first != second {
			return mapOrder(first)
		}
		return strings.Compare(a, b)
	})
	for i, name := range names {
		line := name
		if !slices.Contains(object.Required, name) {
			line += " (optional)"
		}
		if about := strings.Join(strings.Fields(object.Properties[name].Description), " "); about != "" {
			line += ": " + about
		}
		names[i] = line
	}
	return strings.Join(names, "\n")
}

func mapOrder(first bool) int {
	if first {
		return -1
	}
	return 1
}

// grantAction saves the choices for one tool. An effect holds only for the
// exact definition that the person saw.
func (c *capabilityCatalog) grantAction() (captypes.Action, error) {
	form, before := c.model.capabilityDraft, c.draftOriginal.Connection
	if before == nil || !reflect.DeepEqual(*before, c.model.capabilities.Connections[c.id]) {
		return captypes.Action{}, errors.New("this server changed. Go back and open the tool again")
	}
	if !slices.ContainsFunc(c.connectionState().Tools, func(tool captypes.Tool) bool {
		return tool.OriginalName == c.tool.OriginalName && tool.Fingerprint == c.tool.Fingerprint
	}) {
		return captypes.Action{}, errors.New("this tool changed. Go back and open it again")
	}
	connection := captypes.Clone(captypes.Settings{Connections: map[string]captypes.ConnectionConfig{c.id: *before}}).Connections[c.id]
	rule := captypes.ToolGrant{Disabled: !ui.BoolFieldValue(form.Field("grant-enabled"))}
	if field := form.Field("grant-effect"); field != nil && field.Value.String() != "" {
		rule.Effect, rule.Scope, rule.Fingerprint = captypes.Effect(field.Value.String()), strings.TrimSpace(form.Field("grant-scope").Value.String()), c.tool.Fingerprint
		if rule.Scope == "" {
			return captypes.Action{}, errors.New("say what the tool works on")
		}
	}
	if connection.Grants == nil {
		connection.Grants = make(map[string]captypes.ToolGrant)
	}
	if rule == (captypes.ToolGrant{}) {
		delete(connection.Grants, c.tool.OriginalName)
	} else {
		connection.Grants[c.tool.OriginalName] = rule
	}
	return captypes.Action{Operation: "save-connection", Kind: captypes.KindMCP, ID: c.id, Connection: &connection}, nil
}

// skillFolder ends a folder with the skill's name. The core, which may run
// on another computer, resolves the path, so the separator comes from what
// the person typed, never from this computer: "skills" is "skills/guide" on
// every system, and `C:\work\skills` keeps its backslashes.
func skillFolder(folder, name string) string {
	trimmed := strings.TrimRight(folder, `/\`)
	if trimmed == "" && folder != "" {
		return folder[:1] + name
	}
	if trimmed[strings.LastIndexAny(trimmed, `/\`)+1:] == name {
		return trimmed
	}
	separator := "/"
	if strings.Contains(trimmed, `\`) && !strings.Contains(trimmed, "/") {
		separator = `\`
	}
	if trimmed == "" {
		return name
	}
	return trimmed + separator + name
}
