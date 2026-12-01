package setting

// Updates says how Crude installs its new releases. It is an application
// choice: a workspace cannot change it.
type Updates struct {
	// Mode is UpdatesAutomatic (stored as absent), UpdatesNotify or UpdatesOff.
	Mode string `json:"mode,omitempty"`
}

// Update modes.
const (
	// UpdatesAutomatic downloads and installs a new release in the
	// background. The running Crude keeps its version until it restarts.
	UpdatesAutomatic = "automatic"
	// UpdatesNotify checks for new releases and shows them; the user
	// installs one with a button.
	UpdatesNotify = "notify"
	// UpdatesOff makes no automatic check. The user can still check.
	UpdatesOff = "off"
)

// ModeOrDefault is the effective mode. An unknown value is automatic, the
// default, so a damaged choice never stops updates silently.
func (u Updates) ModeOrDefault() string {
	switch u.Mode {
	case UpdatesNotify, UpdatesOff:
		return u.Mode
	}
	return UpdatesAutomatic
}
