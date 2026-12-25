package safety

import (
	"encoding/base64"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf16"

	"crude/types/command"
)

// Most of what an agent runs is ordinary: shells and launchers around known
// tools, interpreters running the project's code, the GitHub CLI and
// PowerShell cmdlets. Recognized reads can run without a prompt. Recognized
// programs with unchecked code still need a decision.

// commandName is the lowercase program name used to look a command up:
// the base name without the Windows program suffixes.
func commandName(name string) string {
	base := strings.ToLower(filepath.Base(strings.TrimSpace(name)))
	for _, suffix := range []string{".exe", ".cmd", ".bat", ".com"} {
		if trimmed, ok := strings.CutSuffix(base, suffix); ok && trimmed != "" {
			return trimmed
		}
	}
	return base
}

// readOnlyPrograms only read files or report state, whatever their options.
var readOnlyPrograms = map[string]bool{
	"cygpath": true, "wslpath": true, "base64": true, "sha512sum": true, "sha224sum": true, "sha384sum": true,
	"b2sum": true, "shasum": true, "md5": true, "iconv": true, "numfmt": true, "expr": true,
	"strings": true, "nm": true, "objdump": true, "readelf": true, "size": true,
	"getent": true, "groups": true, "tasklist": true, "systeminfo": true, "ver": true,
	"vol": true, "whereis": true, "lsblk": true, "blkid": true, "findmnt": true,
	"vmstat": true, "iostat": true, "pstree": true, "pidof": true,
	"staticcheck": true, "shellcheck": true, "hadolint": true, "actionlint": true,
	"tokei": true, "scc": true, "difft": true, "colordiff": true, "zcat": true,
	"bzcat": true, "xzcat": true, "tput": true, "clear": true,
	"cls": true, "chcp": true, "test-path": true,
}

// interpreters run the code that their arguments or input give them.
var interpreters = map[string]string{
	"python": "Python", "python3": "Python", "python2": "Python", "py": "Python", "pypy": "Python", "pypy3": "Python",
	"node": "JavaScript", "nodejs": "JavaScript", "deno": "JavaScript", "bun": "JavaScript", "tsx": "TypeScript", "ts-node": "TypeScript",
	"ruby": "Ruby", "perl": "Perl", "php": "PHP", "lua": "Lua", "luajit": "Lua", "rscript": "R",
	"julia": "Julia", "elixir": "Elixir", "erl": "Erlang", "groovy": "Groovy", "kotlin": "Kotlin",
	"osascript": "AppleScript", "wscript": "Windows Script Host", "cscript": "Windows Script Host",
}

// buildTools run the project's own build definitions.
var buildTools = map[string]string{
	"make": "make", "gmake": "make", "mingw32-make": "make", "nmake": "nmake", "ninja": "Ninja",
	"cmake": "CMake", "msbuild": "MSBuild", "gradle": "Gradle", "gradlew": "Gradle", "mvn": "Maven",
	"mvnw": "Maven", "ant": "Ant", "bazel": "Bazel", "bazelisk": "Bazel", "buck2": "Buck", "meson": "Meson",
	"just": "just", "task": "Task", "rake": "Rake", "sbt": "sbt", "dotnet": ".NET", "zig": "Zig",
	"scons": "SCons", "xmake": "xmake", "earthly": "Earthly", "pytest": "pytest", "tox": "tox",
	"nox": "nox", "jest": "Jest", "vitest": "Vitest", "mocha": "Mocha", "phpunit": "PHPUnit",
	"npx": "npx", "pnpx": "pnpx", "bunx": "bunx", "uvx": "uvx", "pipx": "pipx", "uv": "uv",
	"pnpm": "pnpm", "yarn": "Yarn", "poetry": "Poetry", "pdm": "PDM", "hatch": "Hatch",
	"bundle": "Bundler", "composer": "Composer", "swift": "Swift", "flutter": "Flutter", "dart": "Dart",
}

// versionOnly reports a command that only prints its version or help text.
func versionOnly(args []string) bool {
	if len(args) != 2 {
		return false
	}
	switch strings.ToLower(args[1]) {
	case "--version", "-version", "-v", "-vv", "version", "--help", "-help", "-h", "help", "/?":
		return true
	}
	return false
}

// shellLaunchers run a script given with -c or read from their input.
var shellLaunchers = map[string]bool{"sh": true, "bash": true, "zsh": true, "dash": true, "ksh": true, "ash": true, "fish": true}

// scriptOption returns the script a shell runs with -c (`bash -lc 'x'`) and
// whether it reads its script from standard input (`bash -s`, no operand).
func scriptOption(args []string) (script string, fromStdin bool) {
	for i := 1; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--":
			return "", false
		case strings.HasPrefix(a, "--"):
			if a == "--rcfile" || a == "--init-file" {
				i++
			}
		case strings.HasPrefix(a, "-") || strings.HasPrefix(a, "+"):
			if strings.Contains(a[1:], "c") {
				if i+1 < len(args) {
					return args[i+1], false
				}
				return "", false
			}
			if strings.Contains(a[1:], "s") {
				return "", true
			}
			if a == "-o" || a == "+o" {
				i++
			}
		default:
			return "", false
		}
	}
	return "", true
}

// wslCommand returns the command `wsl` runs in Linux: the words after `--`,
// `-e` or `--exec`, or after its own options. A bare `wsl` opens a shell.
func wslCommand(args []string) []string {
	valueFlags := map[string]bool{"-d": true, "--distribution": true, "-u": true, "--user": true, "--cd": true,
		"--shell-type": true, "--distribution-id": true}
	for i := 1; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--" || a == "-e" || a == "--exec":
			return args[i+1:]
		case valueFlags[a]:
			i++
		case strings.HasPrefix(a, "-"):
			if a == "-l" || a == "--list" || a == "--status" || a == "--version" || a == "-v" || a == "--help" {
				return nil
			}
		default:
			return args[i:]
		}
	}
	return nil
}

// powerShellScript returns the script a PowerShell launcher runs: the
// -Command text, a decoded -EncodedCommand, or a script file for -File.
func powerShellScript(args []string) (script, file string, ok bool) {
	for i := 1; i < len(args); i++ {
		a := strings.ToLower(args[i])
		if !strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "/") {
			// PowerShell runs a bare operand as a command.
			return strings.Join(args[i:], " "), "", true
		}
		name := strings.TrimLeft(a, "-/")
		switch {
		case name == "c" || name == "command" || strings.HasPrefix("command", name) && len(name) >= 3:
			return strings.Join(args[i+1:], " "), "", i+1 < len(args)
		case name == "e" || name == "ec" || strings.HasPrefix("encodedcommand", name) && len(name) >= 2:
			if i+1 >= len(args) {
				return "", "", false
			}
			decoded, err := base64.StdEncoding.DecodeString(args[i+1])
			if err != nil || len(decoded)%2 != 0 {
				return "", "", false
			}
			units := make([]uint16, len(decoded)/2)
			for j := range units {
				units[j] = uint16(decoded[2*j]) | uint16(decoded[2*j+1])<<8
			}
			return string(utf16.Decode(units)), "", true
		case name == "f" || name == "file":
			if i+1 < len(args) {
				return "", args[i+1], true
			}
			return "", "", false
		case name == "executionpolicy" || name == "ep" || name == "windowstyle" || name == "w" ||
			name == "workingdirectory" || name == "wd" || name == "configurationname" || name == "outputformat" ||
			name == "of" || name == "inputformat" || name == "if" || name == "psconsolefile" || name == "version":
			i++
		}
	}
	return "", "", false
}

// maxScriptDepth is the most commands that start one another in a line, such as
// a shell that starts a shell. Crude does not check deeper ones.
const (
	maxScriptDepth = 4
	tooManyShells  = "The command starts shells inside shells too deeply for Crude to check."
)

// classifyScript rates a script that a launcher runs as if it were the line
// itself, so `bash -c 'rm -rf build'` is a recursive delete and
// `wsl -- ls` is a read.
func classifyScript(res *CommandSafetyResult, script string, syntax command.Syntax, scope callScope) *CommandSafetyResult {
	if scope.depth >= maxScriptDepth {
		res.Risk = RiskUnknown
		res.Reason = tooManyShells
		return res
	}
	policy := scope.policy
	policy.Syntax = syntax
	policy.depth = scope.depth + 1
	inner := CheckCommandSafetyWithPolicy(script, nil, policy)
	res.Risk, res.Reason, res.Suggestion = inner.Risk, inner.Reason, inner.Suggestion
	res.runsCode = inner.Risk != RiskSafe && inner.hasRunsCode()
	res.Unreadable, res.PersonDecides = inner.Unreadable, inner.PersonDecides
	if inner.Unreadable && riskRank(res.Risk) < riskRank(RiskUnknown) {
		res.Risk = RiskUnknown
	}
	if inner.BaseCommand != "" {
		res.BaseCommand = inner.BaseCommand
	}
	return res
}

// hasRunsCode reports whether the line's riskiest unit runs code.
func (r *CommandSafetyResult) hasRunsCode() bool {
	for _, unit := range r.Units {
		if unit.runsCode && unit.Risk == r.Risk {
			return true
		}
	}
	return false
}

// runsCode marks a command that runs code Crude cannot read.
func runsCode(res *CommandSafetyResult, reason string) *CommandSafetyResult {
	res.Risk = RiskUnknown
	res.Reason = reason
	res.runsCode = true
	return res
}

// interpreterCodeFlags take the code to run as their value; interpreter
// value flags take some other value.
var (
	interpreterCodeFlags  = map[string]bool{"-c": true, "-e": true, "--eval": true, "-p": true, "--print": true, "-r": true, "-E": true, "--command": true}
	interpreterValueFlags = map[string]bool{"-W": true, "-X": true, "--require": true, "--import": true, "-I": true, "-M": true, "--loader": true}
)

// classifyInterpreter rates an interpreter. A version query is a read; any
// other use runs code: a script, -c/-e text or a here-document.
func classifyInterpreter(args []string, language string, res *CommandSafetyResult) *CommandSafetyResult {
	if versionOnly(args) || len(args) == 2 && strings.EqualFold(args[1], "-V") {
		res.Risk = RiskSafe
		return res
	}
	for i := 1; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "-m" && i+1 < len(args):
			return runsCode(res, fmt.Sprintf("Runs the %s module %s.", language, args[i+1]))
		case interpreterCodeFlags[a]:
			return runsCode(res, fmt.Sprintf("Runs %s code that is written in the command.", language))
		case interpreterValueFlags[a]:
			i++
		case a != "" && !strings.HasPrefix(a, "-"):
			return runsCode(res, fmt.Sprintf("Runs the %s script %s.", language, a))
		}
	}
	return runsCode(res, fmt.Sprintf("Runs %s code that is written in the command.", language))
}

// classifyBuildTool rates a build tool, test runner or package runner.
func classifyBuildTool(args []string, tool string, res *CommandSafetyResult) *CommandSafetyResult {
	if versionOnly(args) {
		res.Risk = RiskSafe
		return res
	}
	if tool == "uv" || tool == "pnpm" || tool == "yarn" || tool == "poetry" || tool == "pdm" || tool == "bundle" || tool == "composer" {
		for _, a := range args[1:] {
			switch a {
			case "add", "install", "i", "remove", "uninstall", "update", "upgrade", "sync", "lock", "pip":
				res.Risk = RiskNetwork
				res.Reason = fmt.Sprintf("Installs or updates packages with %s.", tool)
				return res
			}
		}
	}
	return runsCode(res, fmt.Sprintf("Runs the project's %s tasks or tools.", tool))
}

// classifyGitHubCLI rates `gh`: reads are safe, changes to GitHub need
// approval, and deletions are destructive.
func classifyGitHubCLI(args []string, res *CommandSafetyResult) *CommandSafetyResult {
	var words []string
	for _, a := range args[1:] {
		if !strings.HasPrefix(a, "-") {
			words = append(words, a)
		}
	}
	if len(words) == 0 || versionOnly(args) {
		res.Risk = RiskSafe
		return res
	}
	group := words[0]
	action := ""
	if len(words) > 1 {
		action = words[1]
	}
	if group == "api" {
		method := "GET"
		hasBody := false
		for i, a := range args {
			switch {
			case (a == "-X" || a == "--method") && i+1 < len(args):
				method = strings.ToUpper(args[i+1])
			case strings.HasPrefix(a, "--method="):
				method = strings.ToUpper(strings.TrimPrefix(a, "--method="))
			case strings.HasPrefix(a, "-X") && len(a) > 2:
				method = strings.ToUpper(a[2:])
			case strings.HasPrefix(a, "-f") || strings.HasPrefix(a, "-F") ||
				strings.HasPrefix(a, "--field") || strings.HasPrefix(a, "--raw-field") || strings.HasPrefix(a, "--input"):
				hasBody = true
			}
		}
		if !hasBody && (method == "GET" || method == "HEAD") {
			res.Risk = RiskSafe
			return res
		}
		if method == "DELETE" {
			res.Risk = RiskDestructive
			res.Reason = "Deletes data on GitHub."
			return res
		}
		res.Risk = RiskNetwork
		res.Reason = "Changes data on GitHub."
		return res
	}
	switch action {
	case "download":
		res.Risk, res.Reason = RiskProjectWrite, "Downloads files."
		return res
	case "delete", "delete-asset", "archive":
		res.Risk = RiskDestructive
		res.Reason = fmt.Sprintf("Deletes on GitHub: gh %s %s.", group, action)
		return res
	}
	switch group + " " + action {
	case "repo list", "repo view", "pr list", "pr view", "pr status", "pr diff", "pr checks",
		"issue list", "issue view", "issue status", "run list", "run view", "run watch",
		"release list", "release view", "workflow list", "workflow view", "auth status",
		"config get", "config list", "extension list", "alias list", "status ":
		res.Risk = RiskSafe
		return res
	}
	res.Risk = RiskNetwork
	res.Reason = fmt.Sprintf("Changes GitHub: gh %s %s.", group, action)
	return res
}

// awkRunsCommands matches awk programs that start commands or write files.
var awkRunsCommands = regexp.MustCompile(`system\s*\(|\|\s*(getline|")|print[^;}]*>|printf[^;}]*>|fflush\s*\(|close\s*\(`)

// classifyAwk treats awk as a text filter unless its program runs commands,
// writes files, edits in place or comes from a file.
func classifyAwk(args []string, res *CommandSafetyResult) *CommandSafetyResult {
	for i := 1; i < len(args); i++ {
		a := args[i]
		switch {
		case strings.HasPrefix(a, "-f") || strings.HasPrefix(a, "--file"):
			return runsCode(res, "Runs an awk program from a file.")
		case a == "-i" && i+1 < len(args) && args[i+1] == "inplace", a == "-i=inplace", strings.HasPrefix(a, "--include=inplace"):
			res.Risk = RiskProjectWrite
			res.Reason = "Edits files in place."
			return res
		case a == "-F" || a == "-v" || a == "--assign" || a == "--field-separator":
			i++
		case strings.HasPrefix(a, "-i") || strings.HasPrefix(a, "-l") || strings.HasPrefix(a, "-e") ||
			strings.HasPrefix(a, "--include") || strings.HasPrefix(a, "--load") || strings.HasPrefix(a, "--source"):
			return runsCode(res, "Loads more awk code.")
		case strings.HasPrefix(a, "-"):
		default:
			if awkRunsCommands.MatchString(a) {
				return runsCode(res, "The awk program runs commands or writes files.")
			}
			res.Risk = RiskSafe
			return res
		}
	}
	res.Risk = RiskSafe
	return res
}

// Recognize exact read cmdlets. Verb-Noun is also used by user functions
// and external programs, so the verb alone does not establish read access.
var (
	powerShellReadCommands = map[string]bool{
		"get-childitem": true, "get-content": true, "get-item": true, "get-itemproperty": true,
		"get-command": true, "get-process": true, "get-service": true, "get-location": true,
		"get-computerinfo": true, "get-ciminstance": true, "get-filehash": true, "get-date": true,
		"get-help": true, "select-string": true, "select-object": true, "measure-object": true, "get-member": true,
		"test-path": true, "resolve-path": true, "join-path": true, "split-path": true,
		"convertfrom-json": true, "convertfrom-csv": true, "compare-object": true,
	}
	powerShellWriteVerbs = map[string]bool{
		"set": true, "new": true, "add": true, "copy": true, "move": true, "rename": true, "clear": true,
		"export": true, "expand": true, "compress": true, "out": true, "update": true, "save": true,
		"push": true, "pop": true, "mount": true, "lock": true, "unlock": true,
		"stop": true, "suspend": true, "restart": true,
	}
	powerShellAliases = map[string]string{
		"gci": "get-childitem", "ls": "get-childitem", "dir": "get-childitem", "gc": "get-content",
		"cat": "get-content", "type": "get-content", "sls": "select-string", "select": "select-object",
		"where": "where-object", "?": "where-object", "sort": "sort-object", "group": "group-object",
		"measure": "measure-object", "ft": "format-table", "fl": "format-list", "fw": "format-wide",
		"foreach": "foreach-object", "%": "foreach-object", "gm": "get-member", "gi": "get-item",
		"gp": "get-itemproperty", "gl": "get-location", "pwd": "get-location", "echo": "write-output",
		"write": "write-output", "iex": "invoke-expression", "iwr": "invoke-webrequest",
		"irm": "invoke-restmethod", "curl": "invoke-webrequest", "wget": "invoke-webrequest",
		"rm": "remove-item", "del": "remove-item", "erase": "remove-item", "rd": "remove-item",
		"rmdir": "remove-item", "ri": "remove-item", "cp": "copy-item", "copy": "copy-item",
		"mv": "move-item", "move": "move-item", "ni": "new-item", "md": "new-item", "mkdir": "new-item",
		"sc": "set-content", "ac": "add-content", "kill": "stop-process", "spps": "stop-process",
		"saps": "start-process", "start": "start-process", "icm": "invoke-command", "cd": "set-location",
		"sl": "set-location", "chdir": "set-location", "ps": "get-process", "gps": "get-process",
		"tee": "tee-object", "clc": "clear-content", "sleep": "start-sleep",
	}
)

// classifyPowerShellCommand rates a PowerShell cmdlet, or an alias when the
// line is PowerShell. It returns false for any other program.
func classifyPowerShellCommand(args []string, aliases bool, res *CommandSafetyResult) (*CommandSafetyResult, bool) {
	name := strings.ToLower(args[0])
	if alias, ok := powerShellAliases[name]; ok && aliases {
		name = alias
	}
	verb, noun, ok := strings.Cut(name, "-")
	if !ok || verb == "" || noun == "" || strings.ContainsAny(name, `/\.`) {
		return res, false
	}
	recursive, writesFile := false, false
	for _, a := range args[1:] {
		lower := strings.ToLower(a)
		if strings.HasPrefix(lower, "-r") && strings.HasPrefix("-recurse", lower) && len(lower) >= 3 {
			recursive = true
		}
		if lower == "-filepath" || lower == "-path" || lower == "-literalpath" || lower == "-file" {
			writesFile = true
		}
	}
	switch name {
	case "invoke-expression", "invoke-command", "start-process", "start-job", "invoke-item", "add-type", "import-module":
		return runsCode(res, "Runs PowerShell code or another program."), true
	case "invoke-webrequest", "invoke-restmethod", "start-bitstransfer", "send-mailmessage":
		res.Risk = RiskNetwork
		res.Reason = "Network request."
		return res, true
	case "remove-item", "clear-recyclebin", "remove-itemproperty":
		if recursive || res.TargetsSystem {
			res.Risk = RiskDestructive
			res.Reason = "Deletes files and folders."
			return res, true
		}
		res.Risk = RiskProjectWrite
		res.Reason = "Deletes files."
		return res, true
	case "tee-object":
		if writesFile {
			res.Risk = RiskProjectWrite
			res.Reason = "Writes a file."
			return res, true
		}
		res.Risk = RiskSafe
		return res, true
	case "set-location", "push-location", "pop-location", "start-sleep", "write-output", "write-host", "out-string", "out-host", "out-null", "out-default":
		res.Risk = RiskSafe
		return res, true
	case "stop-process", "stop-service", "restart-service", "set-service", "set-executionpolicy", "set-mppreference", "add-mppreference":
		res.Risk = RiskDestructive
		res.Reason = "Changes running services, processes or security settings."
		return res, true
	}
	if powerShellReadCommands[name] {
		res.Risk = RiskSafe
		return res, true
	}
	if powerShellWriteVerbs[verb] || verb == "remove" {
		if res.TargetsSystem {
			res.Risk = RiskDestructive
			res.Reason = "Changes system files or settings."
			return res, true
		}
		res.Risk = RiskProjectWrite
		res.Reason = "Changes files."
		return res, true
	}
	return res, false
}

// classifyArchive rates tar, zip and unzip: listing is a read; packing
// and unpacking write files.
func classifyArchive(name string, args []string, res *CommandSafetyResult) *CommandSafetyResult {
	list := false
	switch name {
	case "unzip":
		list = containsArg(args, "-l") || containsArg(args, "-v") || containsArg(args, "-Z")
	case "tar", "bsdtar":
		// Options can start a subprocess even in list mode. Only recognize
		// the ordinary listing form; all other forms still need review.
		list = len(args) == 3 && (args[1] == "-tf" || args[1] == "-tvf")
	case "7z", "7za":
		list = len(args) > 1 && args[1] == "l"
	}
	if list || versionOnly(args) {
		res.Risk = RiskSafe
		return res
	}
	if res.TargetsSystem {
		res.Risk = RiskDestructive
		res.Reason = "Writes archive files into a system folder."
		return res
	}
	res.Risk = RiskProjectWrite
	res.Reason = "Packs or unpacks archive files."
	return res
}

// classifyWindowsAdmin rates Windows configuration tools: queries are reads,
// changes are destructive because they reach beyond the project.
func classifyWindowsAdmin(name string, args []string, res *CommandSafetyResult) *CommandSafetyResult {
	query := false
	if len(args) > 1 {
		first := strings.ToLower(args[1])
		switch name {
		case "reg":
			query = first == "query"
		case "sc":
			query = first == "query" || first == "queryex" || first == "qc" || first == "getdisplayname"
		case "schtasks":
			query = strings.EqualFold(first, "/query")
		case "netsh":
			query = containsArg(args, "show") || containsArg(args, "dump")
		case "ipconfig":
			query = first == "/all"
		case "netstat", "arp", "route":
			query = name != "route" || first == "print"
		case "wmic":
			query = containsArg(args, "get") && !containsArg(args, "call") && !containsArg(args, "set") && !containsArg(args, "delete")
		}
	} else {
		query = name == "ipconfig" || name == "netstat" || name == "whoami"
	}
	if query {
		res.Risk = RiskSafe
		return res
	}
	res.Risk = RiskDestructive
	res.Reason = fmt.Sprintf("Changes Windows settings with %s.", name)
	return res
}

// classifyLauncher rates shells, wsl and PowerShell by the command they
// launch. It returns false for any other program.
func classifyLauncher(call shellCall, args []string, name string, scope callScope, res *CommandSafetyResult) (*CommandSafetyResult, bool) {
	switch {
	case shellLaunchers[name]:
		if versionOnly(args) {
			res.Risk = RiskSafe
			return res, true
		}
		script, fromStdin := scriptOption(args)
		switch {
		case script != "":
			return classifyScript(res, script, command.SyntaxPOSIX, scope), true
		case fromStdin && call.stdin != "":
			return classifyScript(res, call.stdin, command.SyntaxPOSIX, scope), true
		case fromStdin:
			return runsCode(res, "Starts a shell that reads commands from its input."), true
		}
		for _, a := range args[1:] {
			if !strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "+") {
				return runsCode(res, fmt.Sprintf("Runs the script %s. Crude cannot check what it does.", a)), true
			}
		}
		return runsCode(res, "Starts a shell."), true
	case name == "wsl":
		inner := wslCommand(args)
		if len(inner) == 0 {
			if len(args) == 2 && hasAnyArg(args, "-l", "--list", "--status", "--version", "-v", "--help") ||
				len(args) == 3 && hasAnyArg(args[:2], "-l", "--list") && hasAnyArg(args[2:], "-q", "--quiet", "-v", "--verbose", "--running") {
				res.Risk = RiskSafe
				return res, true
			}
			return runsCode(res, "Starts WSL or runs a WSL command Crude cannot check."), true
		}
		if len(inner) == 1 && strings.ContainsAny(inner[0], " ;|&<>") {
			return classifyScript(res, inner[0], command.SyntaxPOSIX, scope), true
		}
		if scope.depth >= maxScriptDepth {
			res.Risk = RiskUnknown
			res.Reason = tooManyShells
			return res, true
		}
		return classifyCall(shellCall{args: inner, stdin: call.stdin}, callScope{policy: scope.policy, depth: scope.depth + 1}), true
	case name == "powershell" || name == "pwsh":
		if versionOnly(args) {
			res.Risk = RiskSafe
			return res, true
		}
		script, file, ok := powerShellScript(args)
		switch {
		case script == "-" && call.stdin != "", !ok && call.stdin != "":
			return classifyScript(res, call.stdin, command.SyntaxPowerShell, scope), true
		case script != "":
			return classifyScript(res, script, command.SyntaxPowerShell, scope), true
		case file != "":
			return runsCode(res, fmt.Sprintf("Runs the PowerShell script %s. Crude cannot check what it does.", file)), true
		}
		return runsCode(res, "Opens PowerShell."), true
	}
	return res, false
}

// classifyKnownProgram rates the programs this file names. It returns false
// for a program Crude does not know.
func classifyKnownProgram(args []string, name string, scope callScope, res *CommandSafetyResult) (*CommandSafetyResult, bool) {
	powerShell := scope.policy.Syntax == command.SyntaxPowerShell
	if powerShell {
		if verdict, ok := classifyPowerShellCommand(args, true, res); ok {
			return verdict, true
		}
	}
	if language, ok := interpreters[name]; ok {
		return classifyInterpreter(args, language, res), true
	}
	if tool, ok := buildTools[name]; ok {
		return classifyBuildTool(args, tool, res), true
	}
	if readOnlyPrograms[name] {
		res.Risk = RiskSafe
		return res, true
	}
	switch name {
	case "gh":
		return classifyGitHubCLI(args, res), true
	case "awk", "gawk", "mawk", "nawk":
		return classifyAwk(args, res), true
	case "tar", "bsdtar", "zip", "unzip", "7z", "7za", "gzip", "gunzip", "bzip2", "bunzip2", "xz", "unxz", "zstd":
		return classifyArchive(name, args, res), true
	case "reg", "sc", "schtasks", "netsh", "ipconfig", "netstat", "arp", "route", "wmic":
		return classifyWindowsAdmin(name, args, res), true
	case "nslookup", "dig", "host", "whois", "tracert", "traceroute", "pathping":
		res.Risk = RiskNetwork
		res.Reason = "Looks up a network name or route."
		return res, true
	case "taskkill":
		res.Risk = RiskProjectWrite
		res.Reason = "Stops processes."
		return res, true
	case "copy", "xcopy", "move", "ren", "mklink", "attrib", "robocopy":
		if res.TargetsSystem {
			res.Risk = RiskDestructive
			res.Reason = "Changes files in a system folder."
			return res, true
		}
		if name == "robocopy" && (hasAnyArg(args, "/MIR", "/mir", "/PURGE", "/purge", "/MOV", "/mov", "/MOVE", "/move")) {
			res.Risk = RiskDestructive
			res.Reason = "Mirrors or moves folders and deletes the files they do not hold."
			return res, true
		}
		res.Risk = RiskProjectWrite
		res.Reason = "Copies, moves or changes files."
		return res, true
	case "del", "erase", "rd":
		if res.TargetsSystem || hasAnyArg(args, "/s", "/S") {
			res.Risk = RiskDestructive
			res.Reason = "Deletes folders and everything in them."
			return res, true
		}
		res.Risk = RiskProjectWrite
		res.Reason = "Deletes files."
		return res, true
	case "icacls", "takeown", "cacls":
		if name != "takeown" && len(args) == 2 {
			res.Risk = RiskSafe
			return res, true
		}
		res.Risk = RiskDestructive
		res.Reason = "Changes file permissions."
		return res, true
	case "setx":
		res.Risk = RiskDestructive
		res.Reason = "Changes environment variables for later sessions."
		return res, true
	case "certutil":
		if hasAnyArg(args, "-hashfile", "/hashfile", "-dump", "/dump") {
			res.Risk = RiskSafe
			return res, true
		}
	case "pdftotext", "pdfinfo", "pdftoppm", "mutool":
		if name == "pdfinfo" || len(args) > 2 && args[len(args)-1] == "-" {
			res.Risk = RiskSafe
			return res, true
		}
		res.Risk = RiskProjectWrite
		res.Reason = "Converts a document and writes the result to a file."
		return res, true
	case "gopls":
		if hasShortFlag(args, 'w') {
			res.Risk = RiskProjectWrite
			res.Reason = "Changes files in place."
			return res, true
		}
		res.Risk = RiskSafe
		return res, true
	}
	if !powerShell {
		if verdict, ok := classifyPowerShellCommand(args, false, res); ok {
			return verdict, true
		}
	}
	return res, false
}
