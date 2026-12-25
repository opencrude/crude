package settingspages

import (
	"encoding/json"
	"reflect"
	"slices"
	"sort"
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/tui/ui"
	captypes "crude/types/capability"
)

// capabilityViewRequest is a running request with the page that sent it. A
// late answer to changed input can then be told from a current one.
type capabilityViewRequest struct {
	key, name     string
	action        captypes.Action
	form          *ui.FormModel
	draft, entity []byte
}

// queuedCapability waits for the running request.
type queuedCapability struct {
	action captypes.Action
	// chained belongs to the request before it and is dropped with it.
	chained bool
	// key is the page that reads this text. Another page does not need it.
	key string
}

func (c *capabilityCatalog) setMessage(text string, ink ui.SemanticColor) {
	c.message, c.messageInk = strings.Join(strings.Fields(text), " "), ink
}

// slowRequest is the running request that a person waits for and can stop.
// Quick local changes show their result at once and need no notice.
func (c *capabilityCatalog) slowRequest() *captypes.Action {
	pending := c.model.capabilityPending
	if pending == nil || c.pendingText(*pending) == "" {
		return nil
	}
	return pending
}

func (c *capabilityCatalog) pendingText(action captypes.Action) string {
	name := c.nameOf(action.ID)
	switch action.Operation {
	case "connect":
		return "Connecting to " + name + "…"
	case "sign-in":
		return "Waiting for you to sign in to " + name + "…"
	case "refresh-tools":
		return "Reading the tools of " + name + "…"
	case "test":
		return "Testing the connection…"
	case captypes.TestWebSearchRoute:
		return "Testing the search method…"
	case "discover":
		if action.Arguments["for"] == "update" {
			return "Looking for a newer version…"
		}
	case "preview-install", "preview-update":
		return "Reading the details of " + name + "…"
	case "install":
		return "Installing " + name + "…"
	case "update":
		return "Updating " + name + "…"
	case "resource", "prompt":
		return "Reading…"
	}
	return ""
}

// notice is the line above the page's commands: what runs, what happened or
// what waits for the person.
func (c *capabilityCatalog) notice() (string, ui.SemanticColor) {
	if pending := c.slowRequest(); pending != nil {
		return c.pendingText(*pending), ui.ColorMuted
	}
	if c.message != "" {
		return c.message, c.messageInk
	}
	if !c.inItem() && !c.browsing() {
		return c.attention(), ui.ColorWarning
	}
	return "", ui.ColorMuted
}

func (c *capabilityCatalog) nameOf(id string) string {
	for _, entry := range c.installedEntries() {
		if entry.ID == id {
			return entry.Name
		}
	}
	for _, entry := range c.model.capabilityDiscovery[c.kind] {
		if entry.ID == id {
			return entry.Name
		}
	}
	return id
}

// entityBytes is the saved registration of an item. A decision about it is
// void when the bytes changed.
func (c *capabilityCatalog) entityBytes(id string) []byte {
	var entity any
	switch c.kind {
	case captypes.KindSkill:
		entity = c.model.capabilities.Skills[id]
	case captypes.KindMCP:
		entity = c.model.capabilities.Connections[id]
	default:
		entity = c.model.capabilities.Sources[id]
	}
	encoded, _ := json.Marshal(struct {
		Scope  captypes.Scope
		Kind   captypes.Kind
		Entity any
	}{c.model.capabilityScope(), c.kind, entity})
	return encoded
}

// submit sends actions one after another. A later one runs only when the one
// before it worked. During a quick change they wait; a slow request has to
// finish or stop first.
func (c *capabilityCatalog) submit(actions ...captypes.Action) ui.EventResult {
	if len(actions) == 0 {
		return c.changed()
	}
	queued := make([]queuedCapability, len(actions))
	for i, action := range actions {
		queued[i] = queuedCapability{action: action, chained: i > 0}
	}
	if c.model.capabilityBusy(actions[0].Operation) {
		if c.slowRequest() != nil {
			c.setMessage("Wait for the current task, or choose Stop.", ui.ColorWarning)
			return c.changed()
		}
		c.queue = append(c.queue, queued...)
		return c.changed()
	}
	c.queue = append(queued[1:], c.queue...)
	return c.start(actions[0])
}

// later reads a text for the open page as soon as no other request runs.
func (c *capabilityCatalog) later(action captypes.Action) ui.EventResult {
	if !c.model.capabilityBusy(action.Operation) {
		return c.start(action)
	}
	c.queue = slices.DeleteFunc(c.queue, func(q queuedCapability) bool { return q.key != "" })
	c.queue = append(c.queue, queuedCapability{action: action, key: c.viewKey()})
	return c.changed()
}

func (c *capabilityCatalog) start(action captypes.Action) ui.EventResult {
	previous := c.model.capabilitySequence
	sequence, command := c.model.requestCapability(action)
	if command == nil {
		c.setMessage("Wait for the current task, or choose Stop.", ui.ColorWarning)
		return c.changed()
	}
	if _, running := c.model.capabilityRequests[previous]; !running {
		delete(c.requests, previous)
	}
	if action.Operation != "snapshot" {
		form := c.forms[c.viewKey()]
		if c.edit != "" {
			form = c.model.capabilityDraft
		}
		c.requests[sequence] = capabilityViewRequest{key: c.viewKey(), name: c.nameOf(action.ID), action: action, form: form, draft: formDraftBytes(form), entity: c.entityBytes(action.ID)}
		if action.Operation != "discover" && action.Operation != "read-file" {
			c.setMessage("", ui.ColorMuted)
		}
	}
	if c.detail && c.edit == "" {
		c.saveListState()
		c.syncDetail()
	}
	c.actions()
	result := c.changed()
	result.Cmd = command
	return result
}

// ContinueCapabilities settles a finished request and starts the next one that
// waits for it. The shell calls it after every answer.
func (s *WorkspaceSettingsSurface) ContinueCapabilities() tea.Cmd {
	c := s.capCatalog
	if s.model == nil || c.model != s.model {
		return nil
	}
	c.consumeResult()
	for len(c.queue) > 0 && !c.model.capabilityBusy(c.queue[0].action.Operation) {
		next := c.queue[0]
		c.queue = c.queue[1:]
		if next.key == "" || next.key == c.viewKey() {
			return c.start(next.action).Cmd
		}
	}
	return nil
}

// editorSaves are the requests whose answer closes the editor that sent them.
var editorSaves = []string{"save-connection", "set-secrets", "save-skill", "save-source", "create-skill", "add-local", "import", "make-local-copy", captypes.SaveWebSearchRoute}

func (c *capabilityCatalog) consumeResult() {
	result := c.model.capabilityResult
	if result == nil || result.Sequence == c.resultSeen {
		return
	}
	c.resultSeen = result.Sequence
	request, owned := c.requests[result.Sequence]
	if !owned {
		return
	}
	delete(c.requests, result.Sequence)
	if request.action.Operation == "details" {
		c.receiveDetails(request, result)
		return
	}
	c.facts = nil // a switch that failed shows its saved value again
	if result.Err != nil {
		for len(c.queue) > 0 && c.queue[0].chained {
			c.queue = c.queue[1:]
		}
		c.setMessage(c.failureText(request, result.Err), ui.ColorError)
	} else {
		c.finish(request, result)
	}
	c.refresh()
}

// receiveDetails updates display fields only. An answer to a different
// source, item, version or page cannot replace the open document.
func (c *capabilityCatalog) receiveDetails(request capabilityViewRequest, result *CapabilityResultMsg) {
	if !c.detail || c.edit != "" || c.viewKey() != request.key || c.id != request.action.ID || c.kind != request.action.Kind {
		return
	}
	defer c.refresh()
	if result.Err != nil || len(result.Entries) != 1 {
		c.setMessage("Could not read all the details. Open the repository to see more.", ui.ColorWarning)
		return
	}
	detail := result.Entries[0]
	if detail.Kind != c.kind || detail.ID != c.id || !c.model.capabilities.Sources[detail.Source].PublicCatalog() {
		return
	}
	for i := range c.model.capabilityDiscovery[c.kind] {
		entry := &c.model.capabilityDiscovery[c.kind][i]
		if entry.ID == detail.ID && entry.Repository == detail.Repository && entry.Source == detail.Source && entry.Version == detail.Version {
			entry.Description, entry.Stars = mapDefault(detail.Description, entry.Description), detail.Stars
			c.publicDetail = detail
			if c.kind == captypes.KindSkill && entry.Description == "" && detail.Document == "" {
				c.setMessage("Could not read the skill. Open the repository to see it.", ui.ColorWarning)
			}
			return
		}
	}
}

func (c *capabilityCatalog) failureText(request capabilityViewRequest, err error) string {
	switch request.action.Operation {
	case "connect":
		return "Could not connect to " + request.name + ". See Log for details."
	case "sign-in":
		return "You are not signed in to " + request.name + ". " + sentence(err.Error())
	case "preview-update":
		return "Crude did not find " + request.name + " in its source."
	case "read-file", "list-files":
		return "Could not read the skill. " + sentence(err.Error())
	}
	return sentence(err.Error())
}

func (c *capabilityCatalog) finish(request capabilityViewRequest, result *CapabilityResultMsg) {
	action := request.action
	done := func(text string) { c.setMessage(text, ui.ColorMuted) }
	// The overview shows the new state itself.
	state := func(text string) {
		if !c.detail || c.detailPage != pageOverview {
			done(text)
		}
	}
	unchanged := func(form *ui.FormModel) bool {
		return form != nil && form == request.form && reflect.DeepEqual(request.draft, formDraftBytes(form))
	}
	if slices.Contains(editorSaves, action.Operation) && c.edit != "" {
		// Typing during the save keeps the editor open with the newer text.
		if unchanged(c.model.capabilityDraft) {
			c.savedEditor(action)
		}
		return
	}
	switch action.Operation {
	case "enable":
		state(request.name + " is on.")
	case "disable":
		state(request.name + " is off.")
	case "connect":
		state("Connected.")
	case "disconnect":
		state("Disconnected.")
	case "sign-in":
		done("Signed in.")
	case "sign-out":
		done("Signed out.")
	case "refresh-tools":
		done("The tools are up to date.")
	case "open-auth-url":
		done("Continue in your browser.")
	case "auth-return":
		for _, field := range c.facts {
			if field.ID == "auth-return" {
				field.Value = ui.StringValue("")
			}
		}
	case "stage-context":
		done("Added to your chat draft. Crude sent nothing yet.")
	case "cancel":
		done("Stopped. Changes that already finished stay.")
		c.queue = nil
		for sequence := range c.requests {
			if _, running := c.model.capabilityRequests[sequence]; !running {
				delete(c.requests, sequence)
			}
		}
	case "remove", "remove-source", "reset-inherited":
		if c.inItem() && c.id == action.ID && (action.Operation != "reset-inherited" || c.edit != "") {
			c.leaveItem()
		}
		done(mapState(action.Operation == "reset-inherited", request.name+" uses the Application settings.", request.name+" is removed."))
	case "discover":
		c.publicDetail = captypes.Entry{}
		if action.Arguments["for"] == "" && c.browsing() {
			c.syncRows()
			done("")
		}
	case "preview-install", "preview-update":
		c.showReview(request, result.Content)
	case "install", "update":
		c.finishInstall(request)
	case "test":
		if !unchanged(c.model.capabilityDraft) {
			c.setMessage("The connection changed. Test it again.", ui.ColorWarning)
			return
		}
		done(mapDefault(result.Content, "The connection works.") + " Choose Save to keep it.")
	case captypes.TestWebSearchRoute:
		done(result.Content)
	case captypes.RemoveWebSearchRoute:
		done("Search method removed.")
	case "list-files":
		var paths []string
		if json.Unmarshal([]byte(result.Content), &paths) != nil {
			c.setMessage("Could not show the file list.", ui.ColorError)
			return
		}
		sort.Strings(paths)
		c.files[action.ID] = paths
		if _, read := c.preview[c.fileKey(c.openPath())]; !read && c.detail && c.detailPage == pageFiles && c.id == action.ID {
			c.queue = append(c.queue, queuedCapability{action: captypes.Action{Operation: "read-file", Kind: c.kind, ID: c.id, Content: c.openPath()}, key: c.viewKey()})
		}
	case "read-file":
		if reflect.DeepEqual(request.entity, c.entityBytes(action.ID)) {
			c.preview[c.fileKey(action.Content)] = capabilityPreview{action: action, content: result.Content, sequence: result.Sequence}
		}
	case "resource", "prompt":
		if !unchanged(c.forms[request.key]) {
			c.setMessage("The values changed. Choose Read again.", ui.ColorWarning)
			return
		}
		preview := capabilityPreview{action: action, content: result.Content, sequence: result.Sequence, draft: request.draft, entity: request.entity}
		c.preview[request.key] = preview
		if !preview.usable() {
			c.setMessage("You cannot add this answer to a chat.", ui.ColorWarning)
		}
	}
}

// savedEditor closes an editor after its save and shows what it changed.
func (c *capabilityCatalog) savedEditor(action captypes.Action) {
	edit := c.edit
	id := c.savedID(action)
	c.closeEditor()
	clear(c.preview)
	clear(c.files)
	message := "Saved."
	switch {
	case edit == webRouteEditor:
		message = "Search method saved. New searches use it."
		key := c.viewKey()
		state := c.views[key]
		state.selected = action.WebSearchRoute.ID
		c.views[key] = state
		c.openPage(webSearchPage)
		c.owner.focusID(c.items.ID())
	case edit == "import":
		message = "Imported. Open a server to connect it."
		c.leaveItem()
	case c.kind == kindSource:
		message = mapState(edit == "add", "Source added.", "Saved.")
		c.leaveItem()
		c.selectRow(id)
	case edit == "edit" || edit == "grant":
		c.openPage(c.detailPage)
		if c.collection() {
			c.owner.focusID(c.items.ID())
		} else {
			c.focusContent()
		}
	case id == "":
		c.leaveItem()
	default:
		// A new item opens, so its next step is in view.
		c.leaveItem()
		c.openItem(id, pageOverview)
		message = "Added."
		if step := c.nextStep(c.entry()); step.operation != "" {
			message += " Choose " + step.label + " to use it."
		} else if c.kind == captypes.KindSkill {
			message += " Agents can use it now."
		}
	}
	c.setMessage(message, ui.ColorMuted)
}

// savedID is the identity of a saved item. The core names a skill that was
// added from a folder, so it is found by that folder.
func (c *capabilityCatalog) savedID(action captypes.Action) string {
	switch {
	case action.Connection != nil:
		return action.Connection.ID
	case action.Source != nil:
		return action.Source.ID
	case action.Skill == nil:
		return c.id
	case action.Skill.ID != "":
		return action.Skill.ID
	}
	folder := strings.TrimRight(action.Skill.Path, `/\`)
	for id, skill := range c.model.capabilities.Skills {
		if saved := strings.TrimRight(skill.Path, `/\`); folder != "" && (saved == folder || strings.HasSuffix(saved, "/"+strings.TrimPrefix(folder, "./"))) {
			return id
		}
	}
	return ""
}

// ---- Install, update and remove ------------------------------------------

func (c *capabilityCatalog) install() ui.EventResult {
	entry := c.entry()
	if c.id == "" || entry.Installed || entry.State == "unsupported" {
		if entry.State == "unsupported" {
			c.setMessage("This does not work here. "+sentence(entry.Reason), ui.ColorWarning)
		}
		return c.changed()
	}
	c.acquisition, c.acquisitionReturnToStore = nil, !c.detail
	return c.submit(captypes.Action{Operation: "preview-install", Kind: c.kind, ID: c.id})
}

// update asks the source of the open item for its current version first: a
// review needs an exact version to compare.
func (c *capabilityCatalog) update() ui.EventResult {
	entry := c.entry()
	if !c.updatable(entry) {
		return c.changed()
	}
	c.acquisition, c.acquisitionReturnToStore = nil, false
	return c.submit(
		captypes.Action{Operation: "discover", Kind: c.kind, Query: entry.Name, Arguments: map[string]string{"source_id": entry.Source, "for": "update"}},
		captypes.Action{Operation: "preview-update", Kind: c.kind, ID: c.id})
}

func (c *capabilityCatalog) showReview(request capabilityViewRequest, content string) {
	var preview captypes.AcquisitionPreview
	if json.Unmarshal([]byte(content), &preview) != nil || preview.Token == "" || preview.ID != request.action.ID || preview.Scope != c.model.capabilityScope() {
		c.setMessage("Could not read the details. Try again.", ui.ColorError)
		return
	}
	if c.edit != "" || c.detail && c.id != preview.ID {
		return // the person went on to something else
	}
	if old := preview.Existing; preview.Operation == "update" && old != nil && old.Version == preview.Candidate.Version && old.Version != "" {
		c.setMessage("You have the latest version.", ui.ColorMuted)
		return
	}
	c.saveListState()
	c.id, c.detail = preview.ID, true
	c.openPage(pageReview)
	c.acquisition, c.facts = &preview, nil
	c.syncDetail()
	c.actions()
	c.owner.focusID(c.bar.ID())
}

// reviewFields is exactly what a confirmed install does.
func (c *capabilityCatalog) reviewFields() []*ui.FieldState {
	preview := c.acquisition
	if preview == nil {
		return nil
	}
	candidate := preview.Candidate
	fields := fact("description", "What it does", candidate.Description)
	fields = append(fields, fact("publisher", "Made by", captypes.PublisherName(candidate))...)
	fields = append(fields, fact("source", "Source", strings.TrimSpace(preview.Source.Name+"\n"+mapDefault(candidate.Repository, preview.Source.Location)))...)
	version := candidate.Version
	if preview.Existing != nil && preview.Existing.Version != "" {
		version = preview.Existing.Version + "\nto " + version
	}
	fields = append(fields, fact("version", "Version", version)...)
	fields = append(fields, fact("digest", "Checksum", candidate.Digest)...)
	fields = append(fields, fact("requirements", "Before you install", strings.Join(preview.Requirements, "\n"))...)
	fields = append(fields, fact("access", "After you install", strings.Join(preview.RequestedAccess, "\n"))...)
	return append(fields, fact("scope", "Available in", mapState(preview.Scope == captypes.ScopeWorkspace, "This workspace", "Every workspace"))...)
}

func (c *capabilityCatalog) confirmInstall() ui.EventResult {
	preview := c.acquisition
	if preview == nil || preview.ID != c.id || preview.Scope != c.model.capabilityScope() {
		c.setMessage("The details changed. Go back and open them again.", ui.ColorWarning)
		return c.changed()
	}
	return c.submit(captypes.Action{Operation: preview.Operation, Kind: preview.Kind, ID: preview.ID, Preview: preview})
}

// finishInstall opens the item that was installed or updated, so its next step
// is in view. Back returns to the search.
func (c *capabilityCatalog) finishInstall(request capabilityViewRequest) {
	clear(c.preview)
	clear(c.files)
	if !c.detail || c.id != request.action.ID {
		c.setMessage(request.name+mapState(request.action.Operation == "update", " is updated.", " is installed."), ui.ColorMuted)
		return
	}
	c.acquisition = nil
	c.openPage(pageOverview)
	c.focusContent()
	message := mapState(request.action.Operation == "update", "Updated.", "Installed.")
	if step := c.nextStep(c.entry()); step.operation != "" {
		message += " Choose " + step.label + " to use it."
	} else if c.kind == captypes.KindSkill {
		message += " Agents can use it now."
	}
	c.setMessage(message, ui.ColorMuted)
}

// requestRemoval asks once before items leave the page.
func (c *capabilityCatalog) requestRemoval(operation string, ids []string) ui.EventResult {
	msg := PromptMsg{Kind: PromptRemoveCapability, capabilityEditor: c, capabilityPreimages: make(map[string][]byte)}
	inherit := operation == "reset-inherited"
	if c.kind == kindSource && !inherit {
		operation = "remove-source"
	}
	managed := true
	for _, id := range ids {
		if id == "" || inherit && !c.inherited(id) || !inherit && !c.removable(id) {
			continue
		}
		msg.CapabilityActions = append(msg.CapabilityActions, captypes.Action{Operation: operation, Kind: c.kind, ID: id, Scope: c.model.capabilityScope()})
		msg.capabilityPreimages[id] = c.entityBytes(id)
		managed = managed && c.model.capabilities.Skills[id].Managed
	}
	if len(msg.CapabilityActions) == 0 {
		return c.changed()
	}
	many := len(msg.CapabilityActions) > 1
	noun := map[captypes.Kind]string{captypes.KindSkill: "skill", captypes.KindMCP: "server", kindSource: "source"}[c.kind]
	msg.Label = c.nameOf(msg.CapabilityActions[0].ID)
	if many {
		msg.Label = countLabel("", "%d "+noun+"s", len(msg.CapabilityActions))
	}
	it := mapState(many, "them", "it")
	msg.Title, msg.Question, msg.Confirm = "Remove "+noun+mapState(many, "s", ""), "Remove "+msg.Label+"?", "Remove"
	switch {
	case inherit:
		msg.Title, msg.Confirm = "Use Application settings", "Use Application settings"
		msg.Question = "Use the Application settings for " + msg.Label + "?"
		msg.Detail = "This workspace drops its own choices for " + it + "."
	case c.kind == captypes.KindSkill && managed:
		msg.Detail = "Agents stop using " + it + ". You can install " + it + " again."
	case c.kind == captypes.KindSkill:
		msg.Detail = "Agents stop using " + it + ". Folders that you added stay on this computer."
	case c.kind == captypes.KindMCP:
		msg.Detail = "Agents stop using " + it + ". Crude forgets the connection and its tool choices."
	default:
		msg.Detail = "Skills and MCP stop searching " + it + ". What you installed stays."
	}
	return c.owner.requestPrompt(msg)
}

// removalRelevant reports that the items of a removal did not change since
// the page asked.
func (c *capabilityCatalog) removalRelevant(msg PromptMsg) bool {
	if msg.capabilityEditor != c || len(msg.CapabilityActions) == 0 || c.model.capabilityPending != nil {
		return false
	}
	for _, action := range msg.CapabilityActions {
		if action.Kind != c.kind || !reflect.DeepEqual(msg.capabilityPreimages[action.ID], c.entityBytes(action.ID)) {
			return false
		}
	}
	return true
}
