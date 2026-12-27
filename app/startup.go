package app

import (
	"fmt"
	"os"
	"strings"

	"crude/types/statuscenter"
	"crude/types/usertext"
)

// StartupPreparation is the non-interactive portion of IDE startup. Operational
// failures are retained as typed repair work while a usable shell configuration
// continues in memory; this function never writes config.json.
type StartupPreparation struct {
	Config   FileConfig
	ResumeID string
	Issues   []statuscenter.OperationIssue
}

func PrepareStartup(flags CLIFlags) StartupPreparation {
	path := ConfigPath()
	fc, loadErr := loadFileConfigFrom(path)
	issues := make([]statuscenter.OperationIssue, 0, 2)
	if loadErr != nil {
		fc = DefaultFileConfig()
		if !os.IsNotExist(loadErr) {
			issues = append(issues, configStartupIssue(path, loadErr))
		}
	}

	resolved, resolveErr := resolveConfigFrom(fc, flags)
	fc = resolved
	if resolveErr != nil {
		issues = append(issues, selectionStartupIssue(resolveErr, flags))
	}

	resumeID, resumeErr := ResolveResume(flags)
	if resumeErr != nil {
		issues = append(issues, resumeStartupIssue(flags.Resume, resumeErr))
	} else {
		return StartupPreparation{Config: fc, ResumeID: resumeID, Issues: issues}
	}
	return StartupPreparation{Config: fc, Issues: issues}
}

func configStartupIssue(path string, err error) statuscenter.OperationIssue {
	return statuscenter.OperationIssue{
		Title: "Configuration needs repair", Summary: "Crude could not read the saved application configuration.",
		Detail: err.Error(), Guidance: "Keep a copy of config.json. Check its permissions and correct the file, or restore your backup of config.json. Then restart Crude.",
		Target: statuscenter.RepairConfigFile, Path: path,
	}
}

func selectionStartupIssue(err error, flags CLIFlags) statuscenter.OperationIssue {
	target := statuscenter.RepairMainAgent
	guidance := "Choose an account and model in Main Agent settings."
	if flags.Account != "" || strings.Contains(err.Error(), "account") || strings.Contains(err.Error(), "credentials") {
		target = statuscenter.RepairAccounts
		guidance = "Check the connection in Accounts."
	}
	return statuscenter.OperationIssue{Title: "Could not use the selected connection", Summary: usertext.Reason(err), Detail: err.Error(), Guidance: guidance, Target: target}
}

func networkStartupIssue(err error) statuscenter.OperationIssue {
	return statuscenter.OperationIssue{Title: "Network settings need repair", Summary: "Outbound network access is blocked because the saved policy is invalid.", Detail: err.Error(), Guidance: "Review Network settings and save a valid proxy, timeout, and certificate policy. Crude will not bypass it with a direct connection.", Target: statuscenter.RepairNetwork}
}

func remoteListenerIssue(err error) statuscenter.OperationIssue {
	return statuscenter.OperationIssue{Title: "Remote access needs attention", Summary: "The local core is available, but its remote listeners could not start.", Detail: err.Error(), Guidance: "Open Application Settings › Network › Remote access. Choose an address and port that are free.", Target: statuscenter.RepairNetwork}
}

func configReloadIssue(err error) statuscenter.OperationIssue {
	return statuscenter.OperationIssue{Title: "Could not load the changed settings", Summary: "Crude cannot use the changes in config.json. The previous settings stay active.", Detail: err.Error(), Guidance: "Correct config.json, then save it again."}
}

func mcpServerIssue(err error) statuscenter.OperationIssue {
	return statuscenter.OperationIssue{Title: "The MCP server needs attention", Summary: "An MCP client account cannot serve its clients.", Detail: err.Error(), Guidance: "Open Application Settings › Accounts and check the MCP client account: its listen address must be free, and it needs an access key.", Target: statuscenter.RepairAccounts}
}

func resumeStartupIssue(id string, err error) statuscenter.OperationIssue {
	return statuscenter.OperationIssue{Title: "Could not reopen the session", Guidance: "Choose a session in the launcher.", Detail: fmt.Sprintf("Requested session: %q\n%s", id, err)}
}
