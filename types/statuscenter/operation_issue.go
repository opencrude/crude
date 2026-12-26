package statuscenter

// RepairTarget identifies an explicit user action, never an automatic fallback
// account, reset, retry, or permission grant.
type RepairTarget string

const (
	// RepairSettings opens application Settings when the user requests a repair.
	RepairSettings RepairTarget = "settings"
	// RepairAccounts opens account settings so the user can choose or add an account.
	RepairAccounts RepairTarget = "accounts"
	// RepairMainAgent opens Settings for the workspace's main agent role.
	RepairMainAgent RepairTarget = "main_agent"
	// RepairNetwork opens the network connection section of Settings.
	RepairNetwork RepairTarget = "network"
	// RepairConfigFile opens the affected configuration file in the editor.
	RepairConfigFile RepairTarget = "config_file"
)

// OperationIssue is presentation-neutral recovery context. The shell stays
// usable, while the affected operation remains unavailable until repaired.
// Detail must be credential-safe. Notices retain the same evidence independently
// of the recovery dialog; inspecting Notices is never required to understand it.
type OperationIssue struct {
	Title    string
	Summary  string
	Detail   string
	Guidance string
	Target   RepairTarget
	Path     string
}

// OperationIssueMsg delivers a later issue onto the frontend owner thread.
type OperationIssueMsg struct{ Issue OperationIssue }

// ResumeStartupMsg asks the frontend owner to activate passive startup resume.
// Account/persistence failures are presented by its normal launcher path.
type ResumeStartupMsg struct{ SessionID string }

// RestoreStartupMsg reopens saved sessions one after another, as an update
// restart found them open. The last one stays selected.
type RestoreStartupMsg struct{ SessionIDs []string }
