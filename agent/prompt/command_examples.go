package prompt

// CommandExamples describes the submitting host and shell, not the core's
// execution shell. It belongs to the new input's retained context, never the
// system prompt or a replay-time environment probe.
func CommandExamples(platform, launchShell string) string {
	var host string
	switch platform {
	case "windows":
		host = "Windows"
	case "linux":
		host = "Linux"
	case "wsl":
		host = "Linux in WSL; do not assume Windows shell syntax"
	case "darwin":
		host = "macOS"
	case "android":
		host = "Android; do not assume a desktop Linux distribution"
	case "termux":
		host = "Termux on Android; do not assume desktop Linux paths or package tools"
	case "freebsd":
		host = "FreeBSD"
	case "openbsd":
		host = "OpenBSD"
	case "netbsd":
		host = "NetBSD"
	case "illumos", "solaris":
		host = platform
	default:
		return ""
	}

	var observed string
	switch launchShell {
	case "pwsh":
		observed = "PowerShell (pwsh; version not checked)"
	case "powershell":
		observed = "Windows PowerShell"
	case "cmd":
		observed = "Command Prompt"
	case "git-bash":
		observed = "Git Bash"
	case "cygwin":
		observed = "Cygwin Bash"
	case "bash", "dash", "sh", "zsh", "fish", "ksh", "ash", "csh", "tcsh", "nu":
		observed = launchShell + " (installation not identified)"
	}
	if observed == "" {
		return "<user_command_environment>" + host + ". The user's shell is unknown. Follow any shell the user names. If shell syntax matters and they did not name one, ask or label the assumed shell. This does not select the agent tool shell.</user_command_environment>"
	}
	return "<user_command_environment>" + host + ". The process that launched this window was " + observed + ". When giving the user a command, follow the shell or target they name; otherwise use this launch shell as a clue and label the example. This does not select the agent tool shell.</user_command_environment>"
}
