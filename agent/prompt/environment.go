package prompt

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"os"
	"os/user"
	"runtime"
	"strings"

	"crude/types/command"
)

func stableEnvironment(workDir, tempDir string, resolvedShell command.Shell) string {
	if workDir == "" {
		workDir, _ = os.Getwd()
	}
	if tempDir == "" {
		tempDir = os.TempDir()
	}
	home := "/unknown"
	homeKeys := []string{"HOME", "USERPROFILE"}
	if runtime.GOOS == "windows" && resolvedShell.Syntax != command.SyntaxPOSIX {
		homeKeys[0], homeKeys[1] = homeKeys[1], homeKeys[0]
	}
	for _, key := range homeKeys {
		if value := strings.TrimSpace(os.Getenv(key)); value != "" {
			home = value
			break
		}
	}
	username, hostname := "unknown", "unknown"
	if current, err := user.Current(); err == nil {
		username = current.Username
	}
	if value, err := os.Hostname(); err == nil {
		hostname = value
	}
	return fmt.Sprintf(`<environment>
<operating_system>%s</operating_system>
<shell>%s</shell>
<user>%s</user>
<host>%s</host>
<home>%s</home>
<working_directory>%s</working_directory>
 <temporary_directory>%s</temporary_directory>
 <temporary_directory_variable>CRUDE_TEMP_DIR</temporary_directory_variable>
<platform_guidance>%s</platform_guidance>
</environment>`, XMLText(fmt.Sprintf("%s/%s", runtime.GOOS, runtime.GOARCH)), XMLText(shellName(resolvedShell)), XMLText(username),
		XMLText(hostname), XMLText(home), XMLText(workDir), XMLText(tempDir), XMLText(shellGuidance(resolvedShell, runtime.GOOS == "windows")))
}

// XMLText escapes value for an element or a quoted attribute of a prompt
// block, as xml.EscapeText does, but keeps line feeds and tabs: multi-line
// data such as a plan, a diff or a guidance file stays readable to the model
// and costs no extra tokens. An XML parser reads both forms the same way.
func XMLText(value string) string {
	return escapeXML(value, "\n\t")
}

// xmlBody leaves quotes readable in element text (not attributes). Encoding
// each JSON quote as a numeric entity costs several tokens per field.
func xmlBody(value string) string {
	return escapeXML(value, "\n\t\"'")
}

func escapeXML(value, literal string) string {
	var escaped bytes.Buffer
	for len(value) > 0 {
		cut := strings.IndexAny(value, literal)
		if cut < 0 {
			cut = len(value)
		}
		if err := xml.EscapeText(&escaped, []byte(value[:cut])); err != nil {
			return ""
		}
		if cut == len(value) {
			break
		}
		escaped.WriteByte(value[cut])
		value = value[cut+1:]
	}
	return escaped.String()
}

// shellName names the shell that runs commands, as the agent should see it.
func shellName(shell command.Shell) string {
	switch {
	case shell.Unavailable != "":
		return shell.Label + " (not available)"
	case shell.Label != "" && shell.Path != "":
		return shell.Label + " (" + shell.Path + ")"
	case shell.Path != "":
		return shell.Path
	}
	return "unknown"
}

// shellGuidance describes the syntax and runtime of the shell that actually
// runs the agent's commands.
func shellGuidance(shell command.Shell, windows bool) string {
	if shell.Unavailable != "" {
		return "Commands cannot run: " + shell.Unavailable + " Tell the user; do not retry commands until the shell is fixed."
	}
	paths := ""
	if windows {
		paths = " Paths are case-insensitive."
	}
	switch shell.Syntax {
	case command.SyntaxCmd:
		return "Commands are cmd.exe command lines: %VAR% expands only defined variables, any other % is literal, and for loops use %i. A quoted argument cannot contain a line break: write a multi-line script to a file in the temporary directory and run that file. Use PowerShell only when its behavior is required. Paths are case-insensitive; do not assume Unix-only commands exist."
	case command.SyntaxPowerShell:
		text := "Commands run in " + shell.Label + " as a script file, without the user's profile: write PowerShell, not cmd.exe or bash syntax. Multi-line scripts work. Use $env:NAME for environment variables and ; or a new line between statements. The exit code is the last statement's: a failed native program gives its exit code and a failed cmdlet gives 1. Commands that contain ( ), { }, <# or a lone & need the user's approval, because Crude cannot check the code inside them."
		if strings.EqualFold(shell.ID, "powershell") {
			text += " Windows PowerShell 5.1 has no && or ||; use ; or if ($?) { }. It drops embedded double quotes in arguments to native programs: write them as \\\" or put the value in a file."
		} else {
			text += " Use && to run the next pipeline only on success, or || only on failure."
		}
		if windows {
			text += ` Use native paths such as C:\Users\name and Get-Command to find installed tools. Do not assume Unix utilities or /c paths are available.`
		}
		return text + paths
	}
	if windows {
		text := "Commands run in " + shell.Label + ": write bash as on Linux. The command reaches bash byte for byte, so quotes, pipes, $(...), here-documents and multi-line scripts work. GNU tools (grep, sed, awk, find, head, xargs) and Windows programs on PATH both run. Write paths as C:/Users/name, which bash and the file tools both accept. Git Bash converts arguments that look like POSIX paths, such as /d, when it starts a Windows program; put MSYS_NO_PATHCONV=1 before that command when the conversion is wrong."
		if shell.ID == "git-bash" {
			text += " If a tool is missing or fails where it uses a terminal, pipe, or helper, run type -a on the tool and its helpers in this shell. Git Bash can find both MSYS and Windows-native builds. Prefer a compatible set that is already installed. If you need another build, find the package for the required runtime and architecture from its official source. Verify its checksum or signature and follow the tool approval rules before installing. Prefer a task-local path. Leave other installs and the system PATH alone. Test the tool in this shell before retrying."
		}
		return text + paths
	}
	return ""
}
