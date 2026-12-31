package setting

import (
	"encoding/json"
	"fmt"
	"slices"
)

// History controls discovery of sessions saved by other programs. A nil
// Enabled inherits the application value, which defaults to true.
type History struct {
	Enabled       *bool           `json:"enabled,omitempty"`
	HiddenSources []string        `json:"hidden_sources,omitempty"`
	Folders       []HistoryFolder `json:"folders,omitempty"`
}

// HistoryFolder adds an exact store root to one source, not a program binding.
type HistoryFolder struct {
	Source string `json:"source"`
	Path   string `json:"path"`
}

// EnabledValue resolves an absent application choice.
func (h History) EnabledValue() bool { return h.Enabled == nil || *h.Enabled }

// Clone detaches the discovery settings from a mutable settings draft.
func (h History) Clone() History {
	if h.Enabled != nil {
		h.Enabled = new(*h.Enabled)
	}
	h.HiddenSources = slices.Clone(h.HiddenSources)
	h.Folders = slices.Clone(h.Folders)
	return h
}

// WithOverrides applies only the workspace switch. A project can never add a
// path on the host or undo a person's application-wide source filter.
func (h History) WithOverrides(raw json.RawMessage) History {
	h = h.Clone()
	var own struct {
		Enabled *bool `json:"enabled"`
	}
	if json.Unmarshal(raw, &own) == nil && own.Enabled != nil {
		h.Enabled = own.Enabled
	}
	return h
}

// ValidateWorkspaceHistory rejects application-only history lists, including
// attempts to set them by replacing the entire category.
func ValidateWorkspaceHistory(raw json.RawMessage) error {
	if len(raw) == 0 {
		return nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return err
	}
	for key, value := range fields {
		if key != "enabled" {
			return fmt.Errorf("history.%s belongs to application settings", key)
		}
		var enabled bool
		if err := json.Unmarshal(value, &enabled); err != nil {
			return err
		}
	}
	return nil
}
