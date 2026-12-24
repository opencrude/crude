package settingspages

import (
	"context"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/agent/provider"
	"crude/tui/ui"
)

// FetchOpenRouterMsg asks the core for suggestions for the current routing draft.
type FetchOpenRouterMsg struct {
	Target     *Model
	Context    context.Context
	Generation uint64
	Account    provider.Account
	ModelID    string
}

// OpenRouterDirectoryMsg carries only directory data, never the draft's credentials.
type OpenRouterDirectoryMsg struct {
	Target     *Model
	Generation uint64
	Directory  provider.OpenRouterDirectory
	Failed     bool
}

var providerFields = [...]string{"openrouter-only", "openrouter-ignore", "openrouter-order"}

func (r *openRouterEditor) resetDirectory() {
	if r.cancelDirectory != nil {
		r.cancelDirectory()
		r.cancelDirectory = nil
	}
	r.directoryGeneration = 0
	r.options, r.directoryModel, r.directoryNotice = nil, "", ""
}

// CancelOpenRouter stops a pending lookup when the page or draft goes away.
func (m *Model) CancelOpenRouter() {
	if m != nil && m.accountEditor != nil && m.accountEditor.routing != nil {
		m.accountEditor.routing.resetDirectory()
	}
}

func (m *Model) fetchOpenRouterDirectory() tea.Cmd {
	e := m.accountEditor
	if !e.routingOpen() || !e.draft.SupportsOpenRouter() || m.accountBusy {
		return nil
	}
	r := e.routing
	if r.cancelDirectory != nil {
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	r.cancelDirectory = cancel
	r.directoryModel = r.modelID()
	r.directoryGeneration = nextAccountRequest.Add(1)
	r.syncProviderFields()
	msg := FetchOpenRouterMsg{Target: m, Context: ctx, Account: e.effectiveAccount(), ModelID: r.directoryModel, Generation: r.directoryGeneration}
	return func() tea.Msg { return msg }
}

func (m *Model) applyOpenRouterDirectory(msg OpenRouterDirectoryMsg) {
	if m != msg.Target || !m.accountEditor.routingOpen() {
		return
	}
	r := m.accountEditor.routing
	if r.cancelDirectory == nil || r.directoryGeneration != msg.Generation || r.directoryModel != r.modelID() {
		return
	}
	r.cancelDirectory()
	r.cancelDirectory = nil
	r.directoryNotice = ""
	switch {
	case msg.Failed:
		r.directoryNotice = "Could not list providers. Reopen the list or enter an ID."
		r.options = nil
	case msg.Directory.Stale:
		r.directoryNotice = "Showing saved provider IDs. Reopen the list to check prices."
		r.options = slugOptions(msg.Directory.Providers)
	case len(msg.Directory.Providers) == 0:
		r.directoryNotice = "No providers listed. Enter a provider ID."
		r.options = nil
	case r.directoryModel == "":
		r.options = slugOptions(msg.Directory.Providers)
	default:
		r.options = endpointOptions(msg.Directory)
	}
	r.syncProviderFields()
}

func (r *openRouterEditor) syncProviderFields() {
	form := r.rules[r.modelID()]
	for _, id := range providerFields {
		field := form.Field(id)
		field.Loading = r.cancelDirectory != nil && len(r.options) == 0
		field.LoadMessage = "Fetching providers…"
		r.syncSlugOptions(field)
	}
}

func endpointOptions(directory provider.OpenRouterDirectory) []ui.FormOption {
	choices := make([]ui.EndpointChoice, 0, len(directory.Providers))
	byTag := make(map[string]ui.EndpointChoice, len(directory.Endpoints))
	variants := make(map[string]bool)
	for _, e := range directory.Endpoints {
		for tag := e.Tag; ; {
			sep := strings.LastIndexByte(tag, '/')
			if sep < 0 {
				break
			}
			tag = tag[:sep]
			variants[tag] = true
		}
		if _, ok := byTag[e.Tag]; ok {
			// A tag is the smallest routable choice. Do not quote the
			// rates of one serving tier as the price of all its tiers.
			byTag[e.Tag] = ui.EndpointChoice{ID: e.Tag, Detail: "Multiple endpoints"}
			continue
		}
		var detail string
		if e.Uptime != nil {
			detail = strconv.FormatFloat(*e.Uptime, 'f', 1, 64) + "% uptime (5 min)"
		}
		if e.Quantization != "" && e.Quantization != "unknown" {
			if detail != "" {
				detail += ui.TableSep
			}
			detail += e.Quantization
		}
		byTag[e.Tag] = ui.EndpointChoice{ID: e.Tag, Detail: detail, Input: e.Input, Output: e.Output, CacheRead: e.CacheRead, CacheWrite: e.CacheWrite}
	}
	for _, id := range directory.Providers {
		choice, ok := byTag[id]
		if !ok {
			choice = ui.EndpointChoice{ID: id, Detail: "All variants"}
		} else if variants[id] {
			choice.Detail = "Includes variants" + ui.TableSep + choice.Detail
		}
		choices = append(choices, choice)
	}
	return ui.EndpointOptions(choices)
}
