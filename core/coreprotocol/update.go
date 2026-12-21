package coreprotocol

import (
	"slices"
	"time"
)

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
	// UpdateRestartForceMethod restarts Crude into the installed version
	// without waiting: the core stops agents, commands and terminal programs
	// the same way as a forced core stop. Stopped agents stay recoverable.
	// Windows still save or keep unsaved text; Crude never discards it.
	UpdateRestartForceMethod = "core.update.restart_force"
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
	CheckedAt time.Time `json:"checked_at"`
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
	// Blockers lists each piece of work that Waiting summarizes, so a
	// window can show and open it. It is empty unless a restart waits.
	Blockers []UpdateBlocker `json:"blockers,omitempty"`
	// Forced means the restart stops running work instead of waiting.
	Forced bool `json:"forced,omitempty"`
}

// Kinds of UpdateBlocker.
const (
	// UpdateBlockAgent: ID is the root agent; empty for an Incognito agent.
	UpdateBlockAgent = "agent"
	// UpdateBlockTerminal: ID is the terminal.
	UpdateBlockTerminal = "terminal"
	// UpdateBlockWorkspace: other work in the workspace at Root, or a
	// workspace that does not answer.
	UpdateBlockWorkspace = "workspace"
	// UpdateBlockWindow: another Crude window, which the restart cannot close.
	UpdateBlockWindow = "window"
	// UpdateBlockUpdate: the core still downloads or installs an update.
	UpdateBlockUpdate = "update"
)

// UpdateBlocker is one piece of work that a requested restart waits for.
// Name and Detail are user words; Root and ID locate the work.
type UpdateBlocker struct {
	Kind   string `json:"kind"`
	Root   string `json:"root,omitempty"`
	ID     string `json:"id,omitempty"`
	Name   string `json:"name"`
	Detail string `json:"detail,omitempty"`
}

// Equal compares two statuses field by field.
func (s UpdateStatus) Equal(o UpdateStatus) bool {
	return s.State == o.State && s.Mode == o.Mode && s.Current == o.Current && s.Latest == o.Latest &&
		s.Program == o.Program && s.Message == o.Message && s.CheckedAt.Equal(o.CheckedAt) &&
		s.CheckEpoch == o.CheckEpoch && s.CheckSequence == o.CheckSequence && s.CheckRequest == o.CheckRequest &&
		s.Checking == o.Checking && s.CheckError == o.CheckError && s.Restart == o.Restart &&
		s.RestartID == o.RestartID && s.Waiting == o.Waiting && s.Forced == o.Forced &&
		slices.Equal(s.Blockers, o.Blockers)
}
