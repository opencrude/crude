package hostshell

// Invocation describes the actual host and the recognized process that launched
// this window. It does not choose an agent tool shell. An empty shell means unknown.
func Invocation() (platform, shell string) {
	return invocationPlatform(), invokingShell()
}

func unixShellID(name string) string {
	switch name {
	case "bash", "dash", "sh", "zsh", "fish", "ksh", "ash", "csh", "tcsh", "nu", "pwsh":
		return name
	}
	return ""
}
