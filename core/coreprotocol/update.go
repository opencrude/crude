package coreprotocol

import "time"

// Update methods are core-level. Each takes Empty and returns the resulting
// UpdateStatus at once; the work itself continues in the core, which
// publishes later states in every workspace's status topic.
const (
	// UpdateCheckMethod looks for a newer release now, also when automatic
	// checks are off. In automatic mode a newer release is then installed.
	UpdateCheckMethod = "core.update.check"
	// UpdateInstallMethod downloads and installs the newer release now.
	UpdateInstallMethod = "core.update.install"
	// UpdateRestartMethod restarts Crude into the installed version. The
	// restart waits until agents and terminal programs finish; it never
	// stops them.
	UpdateRestartMethod = "core.update.restart"
	// UpdateRestartCancelMethod withdraws a restart that still waits.
	UpdateRestartCancelMethod = "core.update.restart_cancel"
)

// Update states.
const (
	// UpdateDevelopment: source builds neither contact the release service nor
	// show update prompts. Rebuilding the source is their only update path.
	UpdateDevelopment = "development"
	// UpdateCurrent: no newer release is known.
	UpdateCurrent = ""
	// UpdateChecking: the core asks for the latest release.
	UpdateChecking = "checking"
	// UpdateAvailable: a newer release exists and is not installed.
	UpdateAvailable = "available"
	// UpdateDownloading and UpdateInstalling: the core installs Latest.
	UpdateDownloading = "downloading"
	UpdateInstalling  = "installing"
	// UpdateReady: Latest is installed; this core still runs Current.
	UpdateReady = "ready"
	// UpdateFailed: the last check or installation failed; Message says why.
	UpdateFailed = "failed"
	// UpdateUnmanaged: this program was not installed by the Crude
	// installer, so Crude does not replace it. Message says how to update.
	UpdateUnmanaged = "unmanaged"
)

// Restart phases of an update restart.
const (
	// UpdateRestartWaiting: the restart waits for Waiting to end.
	UpdateRestartWaiting = "waiting"
	// UpdateRestartNow: local windows close and open the installed version.
	UpdateRestartNow = "restarting"
)

// UpdateStatus is the core's view of Crude updates. Paths name files on the
// core's host.
type UpdateStatus struct {
	State   string `json:"state,omitempty"`
	Mode    string `json:"mode,omitempty"`
	Current string `json:"current,omitempty"`
	Latest  string `json:"latest,omitempty"`
	// Program is the installed program that a restart opens.
	Program   string    `json:"program,omitempty"`
	Message   string    `json:"message,omitempty"`
	CheckedAt time.Time `json:"checked_at,omitempty"`
	// CheckEpoch is a public fingerprint of the core owning these check numbers.
	CheckEpoch string `json:"check_epoch,omitempty"`
	// CheckSequence is the latest completed manual check, including failures.
	CheckSequence uint64 `json:"check_sequence,omitempty"`
	// CheckRequest identifies the submitted check in its action response only.
	// Replicated status leaves it zero; duplicate pending checks share an ID.
	CheckRequest uint64 `json:"check_request,omitempty"`
	Checking     bool   `json:"checking,omitempty"`
	CheckError   string `json:"check_error,omitempty"`
	Restart      string `json:"restart,omitempty"`
	// RestartID identifies one restart, so a window acts on it once.
	RestartID string `json:"restart_id,omitempty"`
	// Waiting says what a requested restart waits for.
	Waiting string `json:"waiting,omitempty"`
}
