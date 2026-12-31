package settingspages

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/tui/ui"
	"crude/types/capability"
)

type CapabilityRequestMsg struct {
	Target   *Model
	Action   capability.Action
	Sequence uint64
	// Supersedes is a running read this request replaces. With no new
	// sequence this only cancels the read, e.g. Back from a public result.
	Supersedes uint64
}

// CurrentDetails reports whether an asynchronously delivered request still
// belongs to the selected card. Back can arrive before its command runs.
func (msg CapabilityRequestMsg) CurrentDetails() bool {
	if msg.Target == nil {
		return false
	}
	action, ok := msg.Target.capabilityRequests[msg.Sequence]
	return ok && action.Operation == "details" && action.Kind == msg.Action.Kind && action.ID == msg.Action.ID
}

// CapabilitySearchTickMsg fires after the live-search quiet period. Only the
// newest generation for its exact settings model may start a search.
type CapabilitySearchTickMsg struct {
	Target     *Model
	Generation uint64
}

type CapabilityResultMsg struct {
	Target              *Model
	Layout              *CatalogLayout
	Snapshot            capability.Snapshot
	Entries             []capability.Entry
	Content             string
	Action              capability.Action
	Err                 error
	Sequence            uint64
	WorkspaceGeneration uint64
}

var nextCapabilityRequest atomic.Uint64

func (m *Model) SetCapabilitySnapshot(snapshot capability.Snapshot) {
	// Before the first observation the form already has settings.fetch. An
	// absent catalog cannot replace those registrations with an empty map.
	if snapshot.Generation == 0 || snapshot.Generation < m.capabilitySnapshot.Generation {
		return
	}
	encoded, err := json.Marshal(snapshot)
	if err != nil {
		return
	}
	var detached capability.Snapshot
	if json.Unmarshal(encoded, &detached) != nil {
		return
	}
	m.capabilitySnapshot = detached
	m.categorySearch = nil
	settings := capability.Normalize(detached.Settings)
	if m.capabilityScope() == capability.ScopeApplication {
		for id, skill := range settings.Skills {
			if skill.Scope == capability.ScopeWorkspace {
				delete(settings.Skills, id)
				if inherited, exists := m.appDefaults.Capabilities.Skills[id]; exists {
					settings.Skills[id] = inherited
				}
			}
		}
		for id, connection := range settings.Connections {
			if connection.Scope == capability.ScopeWorkspace {
				delete(settings.Connections, id)
				if inherited, exists := m.appDefaults.Capabilities.Connections[id]; exists {
					settings.Connections[id] = inherited
				}
			}
		}
		for id, source := range settings.Sources {
			if source.Scope == capability.ScopeWorkspace {
				delete(settings.Sources, id)
				if inherited, exists := m.appDefaults.Capabilities.Sources[id]; exists {
					settings.Sources[id] = inherited
				}
			}
		}
	}
	m.capabilities.Skills = settings.Skills
	m.capabilities.Connections = settings.Connections
	m.capabilities.Sources = settings.Sources
	m.capabilityRevision++
}

func (m *Model) applyCapabilityResult(result CapabilityResultMsg) {
	action, exists := m.capabilityRequests[result.Sequence]
	if result.Target != m || result.Sequence == 0 || !exists {
		return
	}
	delete(m.capabilityRequests, result.Sequence)
	result.Action = action
	if result.Snapshot.Generation >= m.capabilitySnapshot.Generation && result.Snapshot.Generation != 0 {
		m.SetCapabilitySnapshot(result.Snapshot)
	}
	if (result.Err == nil || len(result.Entries) > 0) && action.Operation == "discover" && action.Arguments["for"] == "" {
		m.capabilityDiscovery[action.Kind] = slices.Clone(result.Entries)
		if m.capabilityDiscoveryQuery == nil {
			m.capabilityDiscoveryQuery = make(map[capability.Kind]capability.Action)
		}
		m.capabilityDiscoveryQuery[action.Kind] = action
		m.capabilityRevision++
	}
	if action.Operation == "snapshot" && result.Sequence != m.capabilitySequence && m.capabilityPending != nil {
		return
	}
	if result.Sequence == m.capabilitySequence {
		m.capabilityPending = nil
	}
	m.capabilityResult = &result
}

// auxiliaryCapability reports a request that runs beside another one.
func auxiliaryCapability(operation string) bool {
	return operation == "snapshot" || operation == "auth-return" || operation == "open-auth-url"
}

// supersedes reports a request that replaces the running one: only the newest
// search and the newest file matter.
func (m *Model) supersedesCapability(operation string) bool {
	if m.capabilityPending != nil && m.capabilityPending.Operation == "details" && operation != "cancel" && !auxiliaryCapability(operation) {
		return true // publisher information never delays an install or a newer search
	}
	return m.capabilityPending != nil && m.capabilityPending.Operation == operation && (operation == "discover" || operation == "read-file")
}

// capabilityBusy reports that operation has to wait for the running request.
func (m *Model) capabilityBusy(operation string) bool {
	return m.capabilityPending != nil && operation != "cancel" && !auxiliaryCapability(operation) && !m.supersedesCapability(operation)
}

func (m *Model) requestCapability(action capability.Action) (uint64, tea.Cmd) {
	auxiliary := auxiliaryCapability(action.Operation)
	if m.capabilityBusy(action.Operation) {
		return 0, nil
	}
	supersedes := uint64(0)
	if m.supersedesCapability(action.Operation) {
		supersedes = m.capabilitySequence
		delete(m.capabilityRequests, supersedes)
		m.capabilityPending = nil
	}
	encoded, err := json.Marshal(action)
	if err != nil {
		return 0, nil
	}
	var detached capability.Action
	if json.Unmarshal(encoded, &detached) != nil {
		return 0, nil
	}
	detached.Scope = m.capabilityScope()
	sequence := nextCapabilityRequest.Add(1)
	if m.capabilityRequests == nil {
		m.capabilityRequests = make(map[uint64]capability.Action)
	}
	if action.Operation == "cancel" && m.capabilityPending != nil {
		detached.ID, detached.Kind = m.capabilityPending.ID, m.capabilityPending.Kind
		detached.Arguments = map[string]string{"sequence": strconv.FormatUint(m.capabilitySequence, 10)}
		clear(m.capabilityRequests)
	}
	m.capabilityRequests[sequence] = detached
	if !auxiliary || m.capabilityPending == nil {
		m.capabilitySequence = sequence
		m.capabilityPending = &detached
		m.capabilityResult = nil
	}
	return sequence, func() tea.Msg {
		return CapabilityRequestMsg{Target: m, Action: detached, Sequence: sequence, Supersedes: supersedes}
	}
}

func (m *Model) capabilityScope() capability.Scope {
	if string(m.Scope()) == string(capability.ScopeWorkspace) {
		return capability.ScopeWorkspace
	}
	return capability.ScopeApplication
}

func (m *Model) buildAcquisitionForm() *ui.FormModel {
	settings := m.capabilities.Acquisition
	selection := ui.SegmentedFieldState("capability-automatic-selection", "Use installed ones", []ui.FormOption{{ID: "on", Label: "When relevant"}, {ID: "off", Label: "Only when asked"}}, settings.AutomaticSelection,
		"An agent can start using a skill or MCP server that you have.")
	mode := ui.SegmentedFieldState("capability-acquisition-mode", "Install new ones", []ui.FormOption{{ID: "manual", Label: "Never"}, {ID: "ask", Label: "Ask first"}, {ID: "automatic", Label: "Approved sources"}}, settings.Mode,
		"For installs that an agent asks for. You can always install one yourself.")
	return formModel(
		ui.SeparatorFieldState("capability-selection", "What agents may do"), selection, mode,
		&ui.FieldState{ID: "capability-sources", Label: "Sources and trust", Type: ui.FieldNav, Target: "settings.capability.sources", Columns: []string{"Registries and repositories"}, Description: "Where Skills and MCP search, and which sources are trusted."},
		ui.SeparatorFieldState("capability-budgets", "Limits"),
		capabilityLimitField("capability-timeout", "Time per install", "seconds", int64(settings.TimeoutSeconds), 0, math.MaxInt64/int64(time.Second), "Leave it empty for no limit."),
		capabilityLimitField("capability-download-bytes", "Largest skill", "MiB", settings.MaxDownloadBytes/mebibyte, 0, math.MaxInt64/mebibyte, "With the files in it. Leave it empty for no limit."),
		capabilityLimitField("capability-max-tools", "Tools per request", "max", int64(settings.MaxTools), 0, math.MaxInt, "More tools cost more tokens. Leave it empty for no limit."),
		capabilityLimitField("capability-schema-bytes", "Tool text per request", "KiB", int64(settings.MaxSchemaBytes)/1024, 0, math.MaxInt/1024, "The descriptions of MCP tools in each request. Leave it empty for no limit."),
	)
}

// capabilityLimitField is a number that can be absent: the empty box says that
// there is no limit, where a bare 0 would say nothing.
func capabilityLimitField(id, label, unit string, value, minimum, maximum int64, description string) *ui.FieldState {
	field := capabilityIntField(id, label, unit, value, minimum, maximum, description)
	return numberOrEmpty(field, value == 0, "No limit")
}

// numberOrEmpty lets a number box be empty when 0 stands for a rule. The words
// in the empty box name that rule.
func numberOrEmpty(field *ui.FieldState, empty bool, words string) *ui.FieldState {
	if empty {
		field.Value, field.Initial = ui.StringValue(""), ui.StringValue("")
	}
	field.Placeholder = words
	number := field.Validator
	field.Validator = func(value ui.FieldValue) []string {
		if strings.TrimSpace(value.String()) == "" {
			return nil
		}
		if number == nil {
			return nil
		}
		return number(value)
	}
	return field
}

// limit reads a limit of the Installs page. An empty box is 0, no limit.
func (m *Model) limit(id string) (int64, error) {
	text := strings.TrimSpace(m.value(catAcquisition, id))
	if text == "" {
		return 0, nil
	}
	return strconv.ParseInt(text, 10, 64)
}

func capabilityIntField(id, label, unit string, value, minimum, maximum int64, description string) *ui.FieldState {
	field := ui.TextFieldState(id, label, strconv.FormatInt(value, 10), description)
	field.Unit = unit
	field.Validator = func(value ui.FieldValue) []string {
		parsed, err := strconv.ParseInt(strings.TrimSpace(value.String()), 10, 64)
		if err != nil || parsed < minimum || parsed > maximum {
			return []string{fmt.Sprintf("Enter a whole number from %d to %d.", minimum, maximum)}
		}
		return nil
	}
	return field
}

func (m *Model) acquisitionFromForm() capability.AcquisitionSettings {
	settings := m.capabilities.Acquisition
	if len(m.categories) <= catAcquisition {
		return settings
	}
	settings.AutomaticSelection = m.value(catAcquisition, "capability-automatic-selection")
	settings.Mode = m.value(catAcquisition, "capability-acquisition-mode")
	if value, err := m.limit("capability-timeout"); err == nil {
		settings.TimeoutSeconds = int(value)
	}
	// Displayed sizes are rounded; an untouched value keeps its exact bytes.
	if value, err := m.limit("capability-download-bytes"); err == nil && value != settings.MaxDownloadBytes/mebibyte {
		settings.MaxDownloadBytes = value * mebibyte
	}
	if value, err := m.limit("capability-max-tools"); err == nil {
		settings.MaxTools = int(value)
	}
	if value, err := m.limit("capability-schema-bytes"); err == nil && int(value) != settings.MaxSchemaBytes/1024 {
		settings.MaxSchemaBytes = int(value) * 1024
	}
	return settings
}

func (m *Model) categorySearchText(index int, category Category) string {
	entries := []string{category.Name, category.Group, category.Description}
	for _, field := range category.Form.Fields() {
		entries = append(entries, field.ID, field.Label, field.Description)
		for _, option := range field.Options {
			entries = append(entries, option.ID, option.Label)
		}
	}
	switch index {
	case catSkills:
		entries = append(entries, "skill-id skill-name skill-path invocation mode instructions files access versions")
		for id, skill := range m.capabilities.Skills {
			entries = append(entries, id+" "+skill.Name+" "+skill.Source+" "+skill.Path)
		}
	case catMCP:
		entries = append(entries, "mcp-id mcp-name mcp-url mcp-command transport environment secret references headers authentication timeout tools resources prompts grants logs")
		for id, connection := range m.capabilities.Connections {
			entries = append(entries, id+" "+connection.Name+" "+connection.URL+" "+connection.Command+" "+connection.Source)
		}
	case catSources:
		entries = append(entries, "source-id source-name source-kind source-location source-revision source-digest trusted disabled")
		for id, source := range m.capabilities.Sources {
			entries = append(entries, id+" "+source.Name+" "+source.Kind+" "+source.Location)
		}
	}
	return strings.Join(entries, " ")
}

func formDraftBytes(form *ui.FormModel) []byte {
	values := make(map[string]string)
	if form != nil {
		for _, field := range form.Fields() {
			if !field.ReadOnly && field.Type != ui.FieldSeparator && field.Type != ui.FieldSpacer && field.Type != ui.FieldNav {
				values[field.ID] = field.Value.String()
			}
		}
	}
	encoded, _ := json.Marshal(values)
	return encoded
}
