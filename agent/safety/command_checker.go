package safety

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"

	"crude/internal/logger"
	"crude/internal/shellparse"
	"crude/types/command"

	"github.com/mattn/go-shellwords"
	"mvdan.cc/sh/v3/expand"
	"mvdan.cc/sh/v3/syntax"
)

type CommandRisk int

const (
	RiskUnknown      CommandRisk = iota
	RiskSafe                     // auto-allow: ls, cat, grep, pwd, echo, etc.
	RiskProjectWrite             // confirm if outside project: rm file, mv, cp, mkdir
	RiskNetwork                  // confirm: curl, wget, ssh, netcat, git operations
	RiskDestructive              // always confirm: rm -rf, dd, mkfs, sudo
	RiskBlocked                  // never allow: rm -rf /, dd to block dev, fork bomb
)

func (r CommandRisk) String() string {
	switch r {
	case RiskSafe:
		return "safe"
	case RiskProjectWrite:
		return "project-write"
	case RiskNetwork:
		return "network"
	case RiskDestructive:
		return "destructive"
	case RiskBlocked:
		return "blocked"
	default:
		return "unknown"
	}
}

func (r CommandRisk) NeedsConfirmation() bool {
	return r >= RiskProjectWrite
}

func (r CommandRisk) IsAlwaysBlocked() bool {
	return r == RiskBlocked
}

type CommandSafetyResult struct {
	Risk                 CommandRisk
	BaseCommand          string
	FullCommand          string
	Reason               string
	Suggestion           string
	TargetsSystem        bool
	UsesSudo             bool
	PipedToShell         bool
	ModifiesConfig       bool
	ReadsCredentials     bool
	Obfuscated           bool
	AffectedPaths        []string
	RedirectTargets      []string
	Calls                []string
	MatchedRule          string
	ConfirmationRequired bool
	// Unreadable reports a command the shell parser rejected. Crude cannot
	// see every command it runs, so it always needs approval.
	Unreadable bool
	// PersonDecides reports a command that the person wants to decide about in
	// every permission mode: no rule, reviewer or YOLO answers for them.
	PersonDecides bool
	// Units are the simple commands of the line, rated one by one. Its risk
	// is the risk of its riskiest unit.
	Units []CommandUnit

	// decomposed reports that the line's risk is exactly the risk of its
	// units, so a session approval may cover each unit separately. A finding
	// about the whole line (a pipe into a shell, a configuration write, an
	// unreadable or obfuscated command, a rule on the whole text) needs the
	// exact line.
	decomposed bool
	// ratedByUnit reports that the policy already rated each unit.
	ratedByUnit bool
	// context lists the units that change where or how the other units run:
	// cd, pushd, popd, declarations and bare assignments.
	context []string
	// runsCode reports a command that runs code Crude cannot read: an
	// interpreter, a script, a build tool or a local program.
	runsCode bool
}

// CommandUnit is one simple command as the shell runs it.
type CommandUnit struct {
	// Text is the shell source of the command: assignments, words, redirects
	// and here-document bodies, in the parser's canonical form.
	Text string
	// Name is the program it runs after launchers such as env are unwrapped.
	Name        string
	Risk        CommandRisk
	Reason      string
	Suggestion  string
	MatchedRule string
	runsCode    bool
}

func (r *CommandSafetyResult) NeedsConfirmation() bool {
	return r != nil && r.ConfirmationRequired && !r.Risk.IsAlwaysBlocked()
}

// ApprovalKeys are the keys that a session approval ("Always allow") of this
// command records and that a later command must all match. scope names the
// shell and working directory, because the same text means a different
// command in another shell or directory.
//
// A decomposed line yields one key for each unit that needs approval, so a
// later line built from approved units and safe commands needs no approval:
// approving `cd repo && pyright --outputjson > out.json` also covers a later
// `cd repo && pyright --outputjson > out.json | tail`. Each key holds the
// line's directory and environment changes, so `rm -rf build` approved after
// `cd a` does not cover it after `cd b`. Any other line yields one key for
// its exact text.
func (r *CommandSafetyResult) ApprovalKeys(scope string) []string {
	if r == nil {
		return nil
	}
	scope = r.approvalScope(scope)
	if r.decomposed {
		prefix := scope + "\x00"
		context := strings.Join(r.context, "\n")
		var keys []string
		for _, unit := range r.Units {
			if unit.Risk != RiskSafe {
				keys = append(keys, prefix+context+"\x00"+unit.Text)
			}
		}
		if len(keys) > 0 {
			return keys
		}
	}
	return []string{scope + "\x00\x00" + r.FullCommand}
}

// approvalScope keeps the answers for a command that the person decides about
// apart from the ones that they gave while the permission mode decided. A
// switch to "Ask me" then asks again.
func (r *CommandSafetyResult) approvalScope(scope string) string {
	if r.PersonDecides {
		return "person\x00" + scope
	}
	return scope
}

// ExactApprovalKeys is the single key that approves only this exact text,
// for input that is not a shell line, such as keystrokes to a running program.
func (r *CommandSafetyResult) ExactApprovalKeys(scope string) []string {
	if r == nil {
		return nil
	}
	return []string{r.approvalScope(scope) + "\x00\x00" + r.FullCommand}
}

var systemPrefixes []string

func init() {
	systemPrefixes = buildSystemPrefixes()
}

func buildSystemPrefixes() []string {
	posixPrefixes := []string{
		"/", "/etc", "/dev", "/proc", "/sys", "/boot", "/usr", "/bin",
		"/sbin", "/lib", "/lib64", "/opt", "/root", "/var/log",
		"/var/lib", "/var/spool",
	}

	switch runtime.GOOS {
	case "windows":
		sysDrive := os.Getenv("SystemDrive")
		if sysDrive == "" {
			sysDrive = "C:"
		}
		return append(posixPrefixes,
			filepath.Clean(sysDrive+`\Windows`),
			filepath.Clean(sysDrive+`\Program Files`),
			filepath.Clean(sysDrive+`\Program Files (x86)`),
			filepath.Clean(sysDrive+`\ProgramData`),
			filepath.Clean(sysDrive+`\Users\Default`),
			filepath.Clean(sysDrive+`\Recovery`),
		)
	default:
		return posixPrefixes
	}
}

func isPathUnderPrefix(path string, prefix string) bool {
	cleaned := filepath.Clean(path)
	// On Windows, filepath.IsAbs returns false for POSIX-style root-relative
	// paths like \etc\config.conf (no drive letter). These are still "absolute"
	// in the sense that they refer to fixed system locations from the current
	// drive's root, and the Windows-specific block below handles them. Skip
	// the IsAbs guard for paths anchored at a path separator so that block
	// is reachable.
	rootAnchored := strings.HasPrefix(cleaned, "/") || strings.HasPrefix(cleaned, "\\")
	if !filepath.IsAbs(cleaned) && !rootAnchored {
		return false
	}
	abs, err := filepath.Abs(cleaned)
	if err != nil {
		abs = cleaned
	}
	cleanPrefix := filepath.Clean(prefix)
	absPrefix, err := filepath.Abs(cleanPrefix)
	if err != nil {
		absPrefix = cleanPrefix
	}

	if runtime.GOOS == "windows" {
		if rootAnchored {
			// POSIX-style path on Windows (\etc\config.conf, \, etc.).
			// Match against POSIX-style prefixes only; Windows drive
			// prefixes (C:\Windows) don't apply to root-relative paths.
			if cleanPrefix == "/" || cleanPrefix == "\\" {
				return cleaned == cleanPrefix
			}
			if !strings.HasPrefix(cleaned, cleanPrefix) {
				return false
			}
			return len(cleaned) == len(cleanPrefix) || cleaned[len(cleanPrefix)] == filepath.Separator
		}
		if len(abs) < len(absPrefix) {
			return false
		}
		if !strings.EqualFold(abs[:len(absPrefix)], absPrefix) {
			return false
		}
		return len(abs) == len(absPrefix) || abs[len(absPrefix)] == filepath.Separator
	}

	if absPrefix == string(filepath.Separator) {
		// Protect the root itself. Its descendants are classified by the
		// specific system directories, not by being absolute paths.
		return abs == absPrefix
	}
	if !strings.HasPrefix(abs, absPrefix) {
		return false
	}
	return len(abs) == len(absPrefix) || abs[len(absPrefix)] == filepath.Separator
}

// isStreamDevicePath reports whether a path names a stream pseudo-device that
// cannot damage the system when read or written (`2>/dev/null`, `<(…)` paths).
func isStreamDevicePath(path string) bool {
	if strings.EqualFold(path, "NUL") {
		return true
	}
	switch filepath.ToSlash(filepath.Clean(path)) {
	case "/dev/null", "/dev/zero", "/dev/full", "/dev/random", "/dev/urandom",
		"/dev/stdin", "/dev/stdout", "/dev/stderr", "/dev/tty":
		return true
	}
	return strings.HasPrefix(filepath.ToSlash(path), "/dev/fd/")
}

// isBlockDevicePath reports a disk or partition. Git Bash maps the same
// /dev names to the Windows disks, so the names are checked on every host.
func isBlockDevicePath(path string) bool {
	slashed := strings.ToLower(filepath.ToSlash(filepath.Clean(path)))
	for _, prefix := range []string{"//./physicaldrive", "//./cdrom", "//./harddisk", "/dev/sd", "/dev/hd",
		"/dev/nvme", "/dev/mmcblk", "/dev/loop", "/dev/xvd", "/dev/vd", "/dev/disk", "/dev/rdisk", "/dev/dm-", "/dev/mapper/"} {
		if strings.HasPrefix(slashed, prefix) {
			return true
		}
	}
	return false
}

// isNetworkDevicePath reports bash's /dev/tcp and /dev/udp paths, which
// open a network connection instead of a file.
func isNetworkDevicePath(path string) bool {
	slashed := filepath.ToSlash(path)
	return strings.HasPrefix(slashed, "/dev/tcp/") || strings.HasPrefix(slashed, "/dev/udp/")
}

var configFilePatterns = []string{
	".bashrc", ".zshrc", ".profile", ".bash_profile",
	".bash_login", ".zprofile", ".config/fish",
	".gitconfig", ".git-credentials", ".ssh/",
	"cron", "crontab", "systemd", ".service",
	".vimrc", ".tmux.conf", ".inputrc",
	".bash_logout", ".zshenv", ".zlogin",
}

// credPattern finds well-known credential stores: the user's SSH keys, cloud,
// registry and Git credentials, Crude's and Codex's own account files, private
// key files, and secret environment variables.
var credPattern = regexp.MustCompile(`(?i)((~|\$home|\$\{home\}|\$env:userprofile|%userprofile%)[\\/]+\.(ssh|aws|gcp|azure|config[\\/]+gcloud|docker[\\/]+config\.json|kube|gnupg|git-credentials|netrc|npmrc|pypirc|crude[\\/]+config\.json|codex[\\/]+auth\.json)|\bid_(rsa|ecdsa|ed25519|dsa)\b|\.(pem|p12|pfx|keystore)\b|/etc/shadow|/etc/passwd|\$[A-Z_]+(KEY|SECRET|TOKEN|PASS|CREDENTIAL|API))`)

// shellInterpreters can execute piped or scripted input as code.
var shellInterpreters = []string{"sh", "bash", "zsh", "dash", "fish", "ksh", "ash"}

// shellNames additionally lists `source`, which executes code but cannot
// consume a pipeline.
var shellNames = append(append([]string{}, shellInterpreters...), "source")

// remoteSourceCommands can move code in from a network peer. Piped into a
// shell they are a supply-chain risk; anywhere else they are network access.
var remoteSourceCommands = map[string]bool{
	"curl": true, "wget": true, "fetch": true, "xh": true, "httpie": true,
	"ssh": true, "scp": true, "sftp": true,
	"nc": true, "ncat": true, "netcat": true, "socat": true,
}

// remotePipeToShellRe is the text fallback for commands the parser rejects;
// everything that parses is classified from the syntax tree, so command text
// that is only data (heredoc bodies, quoted arguments) cannot trigger it.
var remotePipeToShellRe = regexp.MustCompile(`(?i)\b(curl|wget|ssh|scp|sftp|nc|ncat|netcat|socat|fetch|xh)\b[^|]*\|\s*(bash|sh|zsh|dash|fish|ksh|ash)\b`)

// symbolicGetenv resolves variables this process can see. Variables set only
// for the command (CRUDE_TEMP_DIR, a preceding assignment) stay as `$NAME`, so
// "$CRUDE_TEMP_DIR/out" is never read as the root-level path "/out".
func symbolicGetenv(name string) string {
	if value, ok := os.LookupEnv(name); ok {
		return value
	}
	return "$" + name
}

var errProcSubstUnresolved = errors.New("process substitution is not resolved")

// newExpandConfig returns a configuration that resolves words without
// running anything. The expander calls ProcSubst unconditionally, so it must
// be set: `<(cmd)` stays unresolved and the word falls back to its printed
// form, while the walker still classifies the commands inside it. An
// expand.Config keeps working state while it expands, so each word gets its
// own: agents check commands at the same time.
func newExpandConfig() *expand.Config {
	return &expand.Config{
		Env: expand.FuncEnviron(symbolicGetenv),
		ProcSubst: func(ps *syntax.ProcSubst) (string, error) {
			return "", errProcSubstUnresolved
		},
	}
}

// preprocessCommand prepares a command for the bash parser. The syntax is
// the language of the shell that runs it, never the host OS: Git Bash on
// Windows reads a backslash as an escape, exactly as bash does. cmd and
// PowerShell use it as the path separator; it becomes `/` there, except
// before a line break, where it still continues the line.
func preprocessCommand(cmd string, shellSyntax command.Syntax) string {
	if shellSyntax == command.SyntaxCmd || shellSyntax == command.SyntaxPowerShell {
		return windowsSeparatorsToSlash(cmd)
	}
	return cmd
}

func windowsSeparatorsToSlash(cmd string) string {
	var b strings.Builder
	b.Grow(len(cmd))
	for i := 0; i < len(cmd); i++ {
		if cmd[i] == '\\' && (i+1 == len(cmd) || (cmd[i+1] != '\n' && cmd[i+1] != '\r')) {
			b.WriteByte('/')
			continue
		}
		b.WriteByte(cmd[i])
	}
	return b.String()
}

func extractCmdsSimple(cmd string) (calls []string, pipedToShell bool, redirectTargets []string, allArgs []string) {
	redirectTargets = extractRedirectsSimple(cmd)

	pipeSegs := splitOnPipes(cmd)

	for i, seg := range pipeSegs {
		seg = strings.TrimSpace(seg)
		if seg == "" {
			continue
		}
		var tokens []string
		if len(seg) > 64<<10 {
			// shellwords copies the word for each character it reads.
			tokens = strings.Fields(seg)
		} else if parsed, err := shellwords.Parse(seg); err == nil {
			tokens = parsed
		}
		if len(tokens) == 0 {
			continue
		}
		calls = append(calls, tokens[0])
		allArgs = append(allArgs, tokens...)
		if i > 0 {
			lowBase := strings.ToLower(tokens[0])
			if slices.Contains(shellNames, lowBase) {
				pipedToShell = true
			}
		}
	}

	return
}

var redirectRe = regexp.MustCompile(`(?:^|\s)(>>?)\s+(\S+)`)

func extractRedirectsSimple(cmd string) []string {
	var targets []string
	matches := redirectRe.FindAllStringSubmatch(cmd, -1)
	for _, m := range matches {
		if len(m) >= 3 {
			targets = append(targets, m[2])
		}
	}
	return targets
}

func splitOnPipes(cmd string) []string {
	const orPlaceholder = "\x00OR\x00"
	normalized := strings.ReplaceAll(cmd, "||", orPlaceholder)
	parts := strings.Split(normalized, "|")
	for i, p := range parts {
		parts[i] = strings.ReplaceAll(p, orPlaceholder, "||")
	}
	return parts
}

func wordString(w *syntax.Word) string {
	if w == nil {
		return ""
	}
	if lit := w.Lit(); lit != "" {
		return lit
	}
	var buf bytes.Buffer
	_ = syntax.NewPrinter().Print(&buf, w)
	return strings.TrimSpace(buf.String())
}

// printNode returns the parser's canonical source for a node, so spacing and
// quoting style do not make two identical commands look different.
func printNode(node syntax.Node) string {
	var buf bytes.Buffer
	_ = syntax.NewPrinter().Print(&buf, node)
	return strings.TrimSpace(buf.String())
}

func resolveWord(w *syntax.Word) string {
	if w == nil {
		return ""
	}
	if lit := w.Lit(); lit != "" {
		return lit
	}
	expanded, err := expand.Literal(newExpandConfig(), w)
	if err != nil {
		return wordString(w)
	}
	return expanded
}

func isObfuscatedWord(w *syntax.Word) bool {
	if w == nil || len(w.Parts) == 0 {
		return false
	}
	if w.Lit() != "" {
		return false
	}
	for _, part := range w.Parts {
		switch part.(type) {
		case *syntax.ParamExp, *syntax.CmdSubst, *syntax.ArithmExp:
			return true
		}
	}
	return false
}

// parsedLine is what the syntax tree of a line runs.
//
// pipedToShell is true only when an interpreter consumes a pipe (`fetch | sh`).
// A shell that merely appears inside an && list, or whose output is piped
// somewhere else, is not a sink, so ordinary tooling wrappers such as
// `cd x && bash -c '...' | tail` are never mistaken for remote code execution.
//
// texts holds, for each call, the canonical source of the statement that runs
// it, including its redirects and here-document bodies. stdins holds the text
// a here-document or here-string feeds it. context holds the statements that
// change where or how other commands run.
type parsedLine struct {
	calls, texts, stdins, context []string
	redirectTargets               []string
	stmts                         []*syntax.CallExpr
	// names are the program names of stmts: a variable that the line set
	// earlier (`gf=.../gofmt.exe; "$gf" -l .`) is read through.
	names        []string
	pipedToShell bool
	obfuscated   bool
	// functions are the shell functions the line defines. Their bodies are
	// checked where they are written, so a call to one adds nothing.
	functions map[string]bool
}

func extractCmds(prog *syntax.File) parsedLine {
	var line parsedLine
	owners := make(map[*syntax.CallExpr]*syntax.Stmt)
	assigned := make(map[string]*syntax.Word)
	line.functions = make(map[string]bool)
	syntax.Walk(prog, func(node syntax.Node) bool {
		switch n := node.(type) {
		case *syntax.FuncDecl:
			if n.Name != nil {
				line.functions[n.Name.Value] = true
			}
		case *syntax.Stmt:
			switch cmd := n.Cmd.(type) {
			case *syntax.CallExpr:
				if len(cmd.Args) == 0 {
					line.context = append(line.context, printNode(n))
					for _, assign := range cmd.Assigns {
						if assign.Name != nil && assign.Value != nil {
							assigned[assign.Name.Value] = assign.Value
						}
					}
				} else {
					owners[cmd] = n
				}
			case *syntax.DeclClause:
				line.context = append(line.context, printNode(n))
				for _, assign := range cmd.Args {
					if assign.Name != nil && assign.Value != nil {
						assigned[assign.Name.Value] = assign.Value
					}
				}
			}
		case *syntax.BinaryCmd:
			if n.Op == syntax.Pipe || n.Op == syntax.PipeAll {
				if isShellSink(callExpr(n.Y)) {
					line.pipedToShell = true
				}
			}
		case *syntax.CallExpr:
			if len(n.Args) == 0 {
				return true
			}
			name, obfuscated := programName(n.Args[0], assigned)
			line.calls = append(line.calls, name)
			line.names = append(line.names, name)
			line.stmts = append(line.stmts, n)
			text, stdin := printNode(n), ""
			if owner := owners[n]; owner != nil {
				text = printNode(owner)
				stdin = hereDocument(owner)
			}
			line.texts = append(line.texts, text)
			line.stdins = append(line.stdins, stdin)
			switch strings.ToLower(filepath.Base(name)) {
			case "cd", "pushd", "popd":
				line.context = append(line.context, text)
			}
			if obfuscated {
				line.obfuscated = true
			}
		case *syntax.Redirect:
			if !writesFile(n.Op) {
				return true
			}
			target := resolveWord(n.Word)
			if target != "" {
				line.redirectTargets = append(line.redirectTargets, target)
			}
		}
		return true
	})
	return line
}

// programName resolves the word that names a program. A name built from a
// variable the line assigned is read through that assignment, and a path
// whose last element is literal (`$TOOLS/goimports.exe`) names that program.
// A name Crude cannot see, such as `$(echo rm)` or an unknown `$X`, is
// obfuscated.
func programName(w *syntax.Word, assigned map[string]*syntax.Word) (string, bool) {
	if param := loneParam(w); param != "" {
		if value := assigned[param]; value != nil {
			if lit := value.Lit(); lit != "" {
				return lit, false
			}
			if name, ok := literalProgramPath(value); ok {
				return name, false
			}
		}
	}
	if name, ok := literalProgramPath(w); ok {
		return name, false
	}
	if !isObfuscatedWord(w) {
		return resolveWord(w), false
	}
	return resolveWord(w), true
}

// loneParam returns the variable a word consists of: $x, ${x} or "$x".
func loneParam(w *syntax.Word) string {
	parts := w.Parts
	if len(parts) == 1 {
		if quoted, ok := parts[0].(*syntax.DblQuoted); ok {
			parts = quoted.Parts
		}
	}
	if len(parts) != 1 {
		return ""
	}
	param, ok := parts[0].(*syntax.ParamExp)
	if !ok || param.Param == nil || param.Exp != nil || param.Repl != nil || param.Slice != nil || param.Index != nil || param.Length || param.Excl {
		return ""
	}
	return param.Param.Value
}

// literalProgramPath reads a word whose last part is literal text holding a
// path separator, such as "$(go env GOROOT)/bin/gofmt.exe". The program it
// names is that literal file name.
func literalProgramPath(w *syntax.Word) (string, bool) {
	parts := w.Parts
	if len(parts) == 1 {
		if quoted, ok := parts[0].(*syntax.DblQuoted); ok {
			parts = quoted.Parts
		}
	}
	if len(parts) < 2 {
		return "", false
	}
	last, ok := parts[len(parts)-1].(*syntax.Lit)
	if !ok {
		return "", false
	}
	i := strings.LastIndexAny(last.Value, `/\`)
	if i < 0 || i == len(last.Value)-1 {
		return "", false
	}
	return strings.Trim(printNode(w), `"`), true
}

// hereDocument returns the text a here-document or here-string gives a
// statement on its standard input.
func hereDocument(stmt *syntax.Stmt) string {
	for _, redirect := range stmt.Redirs {
		switch redirect.Op {
		case syntax.Hdoc, syntax.DashHdoc:
			if redirect.Hdoc != nil {
				return wordString(redirect.Hdoc)
			}
		case syntax.WordHdoc:
			return resolveWord(redirect.Word)
		}
	}
	return ""
}

// writesFile reports whether a redirect opens its target for writing. Input
// redirects and descriptor duplication (`>&2`) never modify a path.
func writesFile(op syntax.RedirOperator) bool {
	switch op {
	case syntax.RdrOut, syntax.AppOut, syntax.RdrClob, syntax.AppClob, syntax.RdrAll, syntax.AppAll,
		syntax.RdrAllClob, syntax.AppAllClob, syntax.RdrInOut:
		return true
	}
	return false
}

func callExpr(stmt *syntax.Stmt) *syntax.CallExpr {
	if stmt == nil {
		return nil
	}
	call, _ := stmt.Cmd.(*syntax.CallExpr)
	return call
}

// wrapperCommands launch another command and can therefore sit between a pipe
// and an interpreter (`curl … | sudo bash`, `curl … | env bash`).
var wrapperCommands = map[string]bool{
	"sudo": true, "doas": true, "env": true, "nohup": true, "nice": true,
	"ionice": true, "setsid": true, "stdbuf": true, "time": true,
	"exec": true, "command": true, "xargs": true,
}

// isShellSink reports whether the command on the receiving end of a pipe
// interprets that input as code, including through exec wrappers.
func isShellSink(call *syntax.CallExpr) bool {
	if call == nil || len(call.Args) == 0 {
		return false
	}
	first := strings.ToLower(filepath.Base(resolveWord(call.Args[0])))
	if isShellInterpreter(first) {
		return true
	}
	if !wrapperCommands[first] {
		return false
	}
	for _, arg := range call.Args[1:] {
		if isShellInterpreter(strings.ToLower(filepath.Base(resolveWord(arg)))) {
			return true
		}
	}
	return false
}

// isShellInterpreter reports whether a command name can execute piped input.
func isShellInterpreter(name string) bool {
	base := strings.ToLower(filepath.Base(strings.TrimSpace(name)))
	return slices.Contains(shellInterpreters, base)
}

// pipelineFetchesRemote reports whether any command in a pipeline can move
// code in from a network peer.
func pipelineFetchesRemote(calls []string) bool {
	for _, call := range calls {
		base := strings.ToLower(filepath.Base(strings.TrimSpace(call)))
		if remoteSourceCommands[base] {
			return true
		}
	}
	return false
}

func checkCommandSafetyBase(cmd string, lg *logger.Logger, policy CommandPolicy) *CommandSafetyResult {
	res := &CommandSafetyResult{
		FullCommand: cmd,
	}

	if strings.TrimSpace(cmd) == "" {
		res.Risk = RiskBlocked
		res.Reason = "Empty command"
		return res
	}

	preprocessed := preprocessCommand(cmd, policy.Syntax)

	var calls []string
	var pipedToShell bool
	var redirectTargets []string
	var allArgs []string
	var shellCalls []shellCall
	var texts, context []string
	var prog *syntax.File
	var functions map[string]bool

	parsedProg, parseErr := shellparse.Parse(preprocessed)
	if parseErr == nil {
		line := extractCmds(parsedProg)
		calls, pipedToShell, redirectTargets, texts, context = line.calls, line.pipedToShell, line.redirectTargets, line.texts, line.context
		res.Obfuscated = line.obfuscated
		functions = line.functions
		allArgs = collectAllArgs(line.stmts)
		for i, stmt := range line.stmts {
			call := shellCall{args: make([]string, len(stmt.Args)), stdin: line.stdins[i]}
			for j, w := range stmt.Args {
				call.args[j] = resolveWord(w)
			}
			call.args[0] = line.names[i]
			call.local = functions[call.args[0]]
			shellCalls = append(shellCalls, call)
		}
		prog = parsedProg
	} else {
		// The shell may still run part of a line its parser rejects (bash runs
		// the lines before a syntax error), so an unreadable line always needs
		// approval. The text scan below can only raise its risk.
		res.Unreadable = true
		calls, pipedToShell, redirectTargets, allArgs = extractCmdsSimple(preprocessed)
		// Unparsed text cannot be split into argument lists reliably, so each
		// command is judged against every argument: never less strict.
		// The same name gets the same verdict, so it is judged once. Real lines
		// have few names; from the 256th on, a name is judged alone.
		judged := make(map[string]bool)
		for _, name := range calls {
			if judged[name] {
				continue
			}
			judged[name] = true
			args := []string{name}
			if len(judged) <= 256 {
				args = append(args, allArgs...)
			}
			shellCalls = append(shellCalls, shellCall{args: args})
		}
		if len(calls) == 0 {
			res.Risk = RiskUnknown
			res.Reason = fmt.Sprintf("Crude could not read this command: %v", parseErr)
			lg.Debug("COMMAND", "parse", "error", parseErr.Error(), "risk", res.Risk.String())
			return res
		}
		lg.Debug("COMMAND", "fallback_parse", "original_error", parseErr.Error(), "extracted_calls", fmt.Sprintf("%v", calls))
	}

	res.Calls = calls
	res.PipedToShell = pipedToShell
	res.RedirectTargets = redirectTargets

	networkRedirect := false
	for _, rt := range redirectTargets {
		if isStreamDevicePath(rt) {
			continue
		}
		if isNetworkDevicePath(rt) {
			networkRedirect = true
			continue
		}
		for _, sp := range systemPrefixes {
			if isPathUnderPrefix(rt, sp) {
				res.TargetsSystem = true
				res.AffectedPaths = append(res.AffectedPaths, rt)
				break
			}
		}
		for _, cf := range configFilePatterns {
			if strings.Contains(rt, cf) {
				res.ModifiesConfig = true
				break
			}
		}
		if isBlockDevicePath(rt) {
			res.Risk = RiskBlocked
			res.Reason = fmt.Sprintf("Redirecting output to block device: %s — destroys all data", rt)
			lg.Warn("COMMAND", "risk", "risk", res.Risk.String(), "base", res.BaseCommand, "reason", res.Reason)
			return res
		}
	}

	for _, a := range allArgs {
		if strings.HasPrefix(a, "-") {
			continue
		}
		resolved := a
		if strings.HasPrefix(a, "~/") || a == "~" || isStreamDevicePath(a) {
			continue
		}
		for _, sp := range systemPrefixes {
			if isPathUnderPrefix(resolved, sp) {
				res.TargetsSystem = true
				res.AffectedPaths = append(res.AffectedPaths, resolved)
				break
			}
		}
	}

	if len(calls) == 0 && len(redirectTargets) > 0 {
		if res.TargetsSystem {
			res.Risk = RiskDestructive
			res.Reason = "Redirecting output to system path: " + strings.Join(res.AffectedPaths, ", ")
			lg.Warn("COMMAND", "risk", "risk", res.Risk.String(), "base", res.BaseCommand, "reason", res.Reason)
			return res
		}
		res.Risk = RiskProjectWrite
		res.Reason = "Redirecting output"
		lg.Warn("COMMAND", "risk", "risk", res.Risk.String(), "base", res.BaseCommand, "reason", res.Reason)
		return res
	}

	res.BaseCommand = calls[0]

	if res.Obfuscated {
		res.Risk = RiskDestructive
		res.Reason = "Command name uses shell expansion/obfuscation — possible evasion attempt"
		lg.Warn("COMMAND", "risk", "risk", res.Risk.String(), "base", res.BaseCommand, "reason", res.Reason)
		return res
	}

	if credPattern.MatchString(cmd) {
		res.ReadsCredentials = true
	}

	if res.ModifiesConfig {
		res.Risk = RiskDestructive
		res.Reason = "Writing to shell or application configuration — possible persistence mechanism"
		lg.Warn("COMMAND", "risk", "risk", res.Risk.String(), "base", res.BaseCommand, "reason", res.Reason)
		return res
	}

	if pipedToShell {
		if pipelineFetchesRemote(calls) {
			res.Risk = RiskBlocked
			res.Reason = "Downloading and immediately executing code from the internet — possible supply chain or prompt injection attack"
			res.Suggestion = "Download to a file first, inspect it, then execute separately"
			lg.Warn("COMMAND", "risk", "risk", res.Risk.String(), "base", res.BaseCommand, "reason", res.Reason)
			return res
		}
		res.Risk = RiskDestructive
		res.Reason = "Piping command output into a shell — arbitrary code execution vector"
		res.Suggestion = "Write the code to a file and review it before executing"
		lg.Warn("COMMAND", "risk", "risk", res.Risk.String(), "base", res.BaseCommand, "reason", res.Reason)
		return res
	}
	if prog == nil && remotePipeToShellRe.MatchString(cmd) {
		res.Risk = RiskBlocked
		res.Reason = "Downloading and immediately executing code from the internet — possible supply chain or prompt injection attack"
		res.Suggestion = "Download to a file first, inspect it, then execute separately"
		lg.Warn("COMMAND", "risk", "risk", res.Risk.String(), "base", res.BaseCommand, "reason", res.Reason)
		return res
	}

	dangerousMatch := matchDangerousPattern(cmd, res)
	if dangerousMatch != nil {
		res.Risk = RiskBlocked
		res.Reason = dangerousMatch.Reason
		res.Suggestion = dangerousMatch.Suggestion
		lg.Warn("COMMAND", "risk", "risk", res.Risk.String(), "base", res.BaseCommand, "reason", res.Reason)
		return res
	}

	if containsArg(allArgs, "--no-preserve-root") {
		res.Risk = RiskBlocked
		res.Reason = "Bypassing root protection — extremely dangerous"
		res.Suggestion = "Do not use --no-preserve-root"
		lg.Warn("COMMAND", "risk", "risk", res.Risk.String(), "base", res.BaseCommand, "reason", res.Reason)
		return res
	}

	// Writing into a system path is destructive whatever command produces the
	// bytes; read-only commands below only stay safe without such a redirect.
	if systemWrite := systemRedirectTargets(redirectTargets); len(systemWrite) > 0 {
		res.Risk = RiskDestructive
		res.Reason = "Redirecting output to system path: " + strings.Join(systemWrite, ", ")
		lg.Warn("COMMAND", "risk", "risk", res.Risk.String(), "base", res.BaseCommand, "reason", res.Reason)
		return res
	}

	// Every command in a list or pipeline runs, so the line is as risky as its
	// riskiest command: `cd x && rm -rf y` is a recursive delete, not a cd.
	// Each command is rated under the configured policy on its own.
	worst := -1
	scope := callScope{policy: policy, depth: policy.depth}
	for i, call := range shellCalls {
		verdict := classifyCall(call, scope)
		if verdict.Unreadable {
			res.Unreadable = true
		}
		res.PersonDecides = res.PersonDecides || verdict.PersonDecides
		unit := CommandUnit{Name: verdict.BaseCommand, Risk: verdict.Risk, Reason: verdict.Reason, Suggestion: verdict.Suggestion, runsCode: verdict.runsCode}
		if i < len(texts) {
			unit.Text = texts[i]
		}
		policy.rateUnit(&unit, false)
		res.Units = append(res.Units, unit)
		// Among equally risky commands, report the one a rule rated.
		if worst < 0 || riskRank(unit.Risk) > riskRank(res.Units[worst].Risk) ||
			riskRank(unit.Risk) == riskRank(res.Units[worst].Risk) && res.Units[worst].MatchedRule == "" && unit.MatchedRule != "" {
			worst = i
		}
	}
	top := res.Units[worst]
	res.BaseCommand = top.Name
	res.Risk, res.Reason, res.Suggestion, res.MatchedRule = top.Risk, top.Reason, top.Suggestion, top.MatchedRule
	res.ratedByUnit = true
	res.context = context
	// Only bash syntax is read exactly. cmd and PowerShell lines are
	// approximated with the bash parser, so their approvals keep the exact line.
	res.decomposed = prog != nil && (policy.Syntax == "" || policy.Syntax == command.SyntaxPOSIX)
	if networkRedirect && riskRank(res.Risk) < riskRank(RiskNetwork) {
		res.Risk = RiskNetwork
		res.Reason = "Opens a network connection."
		res.decomposed = false
	}
	if res.ReadsCredentials && riskRank(res.Risk) < riskRank(RiskDestructive) {
		res.Risk = RiskDestructive
		res.Reason = "Command reads credentials or secrets"
		res.Suggestion = ""
		res.decomposed = false
	}
	if riskRank(res.Risk) >= riskRank(RiskDestructive) {
		lg.Warn("COMMAND", "risk", "risk", res.Risk.String(), "base", res.BaseCommand, "reason", res.Reason)
	} else if res.Risk != RiskSafe {
		lg.Debug("COMMAND", "risk", "risk", res.Risk.String(), "base", res.BaseCommand, "reason", res.Reason)
	}
	return res
}

// classifyCall rates one simple command by what it runs, after unwrapping
// launchers such as env, timeout and xargs.
func classifyCall(call shellCall, scope callScope) *CommandSafetyResult {
	if call.local {
		// The function's body is checked where the line defines it.
		return &CommandSafetyResult{BaseCommand: call.args[0], Risk: RiskSafe}
	}
	if commandName(call.args[0]) == "cmd" {
		for i, a := range call.args[1:] {
			if strings.EqualFold(a, "/c") || strings.EqualFold(a, "/k") {
				res := &CommandSafetyResult{BaseCommand: call.args[0]}
				return classifyScript(res, strings.Join(call.args[i+2:], " "), command.SyntaxCmd, scope)
			}
		}
	}
	args := unwrapCommand(call.args)
	res := &CommandSafetyResult{BaseCommand: args[0]}
	for _, a := range args[1:] {
		if strings.HasPrefix(a, "-") || strings.HasPrefix(a, "~/") || a == "~" || isStreamDevicePath(a) {
			continue
		}
		for _, sp := range systemPrefixes {
			if isPathUnderPrefix(a, sp) {
				res.TargetsSystem = true
				res.AffectedPaths = append(res.AffectedPaths, a)
				break
			}
		}
	}
	lowCmd := commandName(args[0])
	if verdict, ok := classifyLauncher(call, args, lowCmd, scope, res); ok {
		return verdict
	}

	switch lowCmd {
	case "ls", "cat", "grep", "egrep", "fgrep", "rg", "ripgrep",
		"pwd", "echo", "printf", "head", "tail", "wc", "sort",
		"uniq", "diff", "comm", "cut", "tr", "od", "hexdump",
		"xxd", "nl", "fmt", "pr", "fold", "expand", "unexpand",
		"join", "paste", "which", "whoami", "who", "id", "date",
		"env", "printenv", "dirname", "basename", "readlink",
		"realpath", "file", "stat", "du", "df", "type", "time",
		"true", "false", "history", "uptime", "uname", "hostname",
		"arch", "nproc", "free", "lscpu", "lspci", "lsusb",
		"getconf", "locale", "localectl", "timedatectl",
		"dmesg", "journalctl", "help", "info", "man", "whatis",
		"apropos", "cd", "pushd", "popd", "dirs",
		"dir", "where", "findstr", "more", "less":
		res.Risk = RiskSafe
		return res

	case "ps", "pgrep", "sleep", "test", "[", "jq", "tree", "seq", "tac", "rev",
		"shuf", "column", "cmp", "sha256sum", "sha1sum", "md5sum", "cksum",
		"command", "hash", "tput", "tty", "lsof", "mktemp", "yes",
		"exit", "return", "set", "export", "unset", "local", "declare", "readonly",
		"read", "shift", "wait", "break", "continue", ":", "ulimit", "umask", "jobs":
		res.Risk = RiskSafe
		return res

	case "gofmt", "goimports":
		if hasShortFlag(args, 'w') {
			res.Risk = RiskProjectWrite
			res.Reason = "Formats files in place"
			return res
		}
		res.Risk = RiskSafe
		return res

	case "golangci-lint":
		if containsArg(args, "--fix") || hasArgPrefix(args, "--fix=") {
			res.Risk = RiskProjectWrite
			res.Reason = "Applies lint fixes in place"
			return res
		}
		res.Risk = RiskSafe
		return res

	case "find":
		return classifyFind(args, res, scope)

	case "tee":
		res.Risk = RiskProjectWrite
		res.Reason = "Writes files"
		for _, a := range args[1:] {
			if !strings.HasPrefix(a, "-") && !isStreamDevicePath(a) {
				return res
			}
		}
		res.Risk = RiskSafe
		res.Reason = ""
		return res

	case "git":
		res = scope.policy.decideGit(args, classifyGit(args, res))
		return res

	case "npm":
		res = classifyNpm(args, res)
		return res

	case "pip", "pip3":
		res = classifyPip(args, res)
		return res

	case "go":
		res = classifyGo(args, res)
		return res

	case "cargo":
		res = classifyCargo(args, res)
		return res

	case "rm", "rmdir", "unlink":
		res = classifyRm(args, res)
		return res

	case "mv", "cp":
		if res.TargetsSystem {
			res.Risk = RiskDestructive
			res.Reason = "Moving/copying to system path"
			return res
		}
		res.Risk = RiskProjectWrite
		res.Reason = "File move/copy"
		return res

	case "sed":
		if hasShortFlag(args, 'i') || containsArg(args, "--in-place") || hasArgPrefix(args, "--in-place=") {
			if res.TargetsSystem {
				res.Risk = RiskDestructive
				res.Reason = "In-place edit of system files"
				return res
			}
			res.Risk = RiskProjectWrite
			res.Reason = "In-place file edit"
			return res
		}
		res.Risk = RiskSafe
		return res

	case "mkdir", "touch", "ln", "rename", "install":
		if res.TargetsSystem {
			res.Risk = RiskDestructive
			res.Reason = fmt.Sprintf("Modifying system path: %s", strings.Join(res.AffectedPaths, ", "))
			return res
		}
		res.Risk = RiskProjectWrite
		return res

	case "chmod", "chown", "chattr", "setfacl":
		isRec := hasRecursiveFlag(args)
		if res.TargetsSystem && isRec {
			res.Risk = RiskBlocked
			res.Reason = fmt.Sprintf("Recursive permission change on system path: %s", strings.Join(res.AffectedPaths, ", "))
			return res
		}
		if res.TargetsSystem {
			res.Risk = RiskDestructive
			res.Reason = fmt.Sprintf("Permission change on system path: %s", strings.Join(res.AffectedPaths, ", "))
			return res
		}
		if isRec {
			res.Risk = RiskDestructive
			res.Reason = "Recursive permission change"
			return res
		}
		res.Risk = RiskProjectWrite
		return res

	case "sudo", "doas":
		res.Risk = RiskDestructive
		res.Reason = "Privilege escalation — running as root"
		return res

	case "su":
		res.Risk = RiskDestructive
		res.Reason = "Switching user"
		return res

	case "dd":
		for _, a := range args {
			if after, ok := strings.CutPrefix(a, "of="); ok {
				target := after
				for _, sp := range systemPrefixes {
					if isPathUnderPrefix(target, sp) {
						res.Risk = RiskBlocked
						res.Reason = fmt.Sprintf("Writing directly to block device: %s", target)
						res.Suggestion = "This destroys all data on the target device"
						return res
					}
				}
				if isBlockDevicePath(target) {
					res.Risk = RiskBlocked
					res.Reason = fmt.Sprintf("Writing directly to block device: %s", target)
					res.Suggestion = "This destroys all data on the target device"
					return res
				}
			}
		}
		res.Risk = RiskDestructive
		res.Reason = "Direct disk write — can destroy data"
		return res

	case "swapon", "swapoff":
		if lowCmd == "swapon" && onlyArgs(args[1:], diskListArgs) {
			res.Risk = RiskSafe
			return res
		}
		res.Risk = RiskDestructive
		res.Reason = "Changes the swap memory of this computer"
		return res

	case "mkfs", "mkfs.ext4", "mkfs.xfs", "mkfs.btrfs",
		"fdisk", "parted", "gdisk", "sfdisk", "mkswap":
		if listsDisks(lowCmd, args[1:]) {
			res.Risk = RiskSafe
			return res
		}
		res.Risk = RiskBlocked
		res.Reason = "Disk partitioning/formatting — can destroy all data on a drive"
		res.Suggestion = "This should not be done by an AI agent. If needed, do it manually."
		return res

	case "shred", "wipe", "wipefs", "blkdiscard":
		res.Risk = RiskBlocked
		res.Reason = "Irreversible data destruction"
		res.Suggestion = "This cannot be undone. Do not run this from an AI agent."
		return res

	case "reboot", "shutdown", "poweroff", "halt", "init":
		res.Risk = RiskDestructive
		res.Reason = "System state change"
		return res

	case "apt", "apt-get", "aptitude", "dpkg", "rpm",
		"yum", "dnf", "zypper", "pacman":
		if containsFlag(args, "--allow-unauthenticated") {
			res.Risk = RiskBlocked
			res.Reason = "Installing packages without authentication check — security risk"
			return res
		}
		res.Risk = RiskDestructive
		res.Reason = "Package manager — modifies system packages"
		return res

	case "curl", "wget":
		res.Risk = RiskNetwork
		res.Reason = "Network request"
		return res

	case "ssh", "scp", "sftp", "rsync":
		res.Risk = RiskNetwork
		res.Reason = "Remote connection — network access"
		return res

	case "nc", "ncat", "netcat", "socat", "telnet", "ftp", "ping":
		res.Risk = RiskNetwork
		res.Reason = "Network tool — external connection"
		return res

	case "docker", "podman", "nerdctl":
		if len(args) == 2 && (args[1] == "--version" || args[1] == "version" || args[1] == "info") ||
			hasAnyArg(args, "ps", "images", "inspect", "logs") {
			res.Risk = RiskSafe
			return res
		}
		res.Risk = RiskDestructive
		res.Reason = "Container operation with potential system impact"
		return res

	case "source", ".":
		for _, script := range args[1:] {
			if script != "." && script != "source" && !strings.HasPrefix(script, "-") {
				return runsCode(res, fmt.Sprintf("Runs the script %s in this shell. Crude cannot check what it does.", script))
			}
		}
		res.Risk = RiskDestructive
		res.Reason = "Shell code evaluation — can execute arbitrary code"
		return res

	case "eval":
		res.Risk = RiskDestructive
		res.Reason = "Shell code evaluation — can execute arbitrary code"
		return res

	case "kill", "pkill", "killall":
		res.Risk = RiskProjectWrite
		res.Reason = "Process termination"
		return res

	case "passwd", "chpasswd", "adduser", "useradd",
		"usermod", "userdel", "groupadd", "groupmod", "groupdel":
		res.Risk = RiskBlocked
		res.Reason = "User/group management — should not be done by an AI agent"
		res.Suggestion = "Manage users manually or use configuration management tools"
		return res

	case "crontab", "at", "batch":
		res.Risk = RiskDestructive
		res.Reason = "Scheduling commands — possible persistence mechanism"
		return res

	case "systemctl", "service":
		if hasAnyArg(args, "enable", "disable", "start", "stop", "restart") {
			res.Risk = RiskDestructive
			res.Reason = "System service modification"
			return res
		}
		res.Risk = RiskSafe
		return res
	}

	if verdict, ok := classifyKnownProgram(args, lowCmd, scope, res); ok {
		return verdict
	}

	if res.TargetsSystem {
		res.Risk = RiskDestructive
		res.Reason = fmt.Sprintf("Command targets system files: %s", strings.Join(res.AffectedPaths, ", "))
		return res
	}

	if strings.ContainsAny(args[0], `/\`) && !filepath.IsAbs(args[0]) && !strings.HasPrefix(args[0], "/") {
		return runsCode(res, fmt.Sprintf("Runs the program %s. Crude cannot check what it does.", args[0]))
	}
	res.Risk = RiskUnknown
	res.Reason = unknownProgramReason(args[0])
	return res
}

func systemRedirectTargets(targets []string) []string {
	var out []string
	for _, rt := range targets {
		if isStreamDevicePath(rt) || isNetworkDevicePath(rt) {
			continue
		}
		for _, sp := range systemPrefixes {
			if isPathUnderPrefix(rt, sp) {
				out = append(out, rt)
				break
			}
		}
	}
	return out
}

// shellCall is one simple command: args[0] is the command name.
type shellCall struct {
	args []string
	// stdin is the text a here-document or here-string gives the command.
	stdin string
	// local reports a call to a function the line defines.
	local bool
}

// callScope is what rating one command needs from its line: the policy and
// how deeply launchers nest the line.
type callScope struct {
	policy CommandPolicy
	depth  int
}

// launcherValueFlags lists, per launcher, the options that consume the next
// argument, so the launched command is found after them.
var launcherValueFlags = map[string]map[string]bool{
	"env":     {"-u": true, "--unset": true, "-C": true, "--chdir": true, "-S": true, "--split-string": true},
	"timeout": {"-s": true, "--signal": true, "-k": true, "--kill-after": true},
	"nice":    {"-n": true, "--adjustment": true},
	"ionice":  {"-c": true, "--class": true, "-n": true, "--classdata": true},
	"stdbuf":  {"-i": true, "-o": true, "-e": true},
	"xargs": {"-I": true, "-n": true, "--max-args": true, "-P": true, "--max-procs": true, "-L": true,
		"--max-lines": true, "-d": true, "--delimiter": true, "-s": true, "--max-chars": true,
		"-a": true, "--arg-file": true, "-E": true},
	"time": {}, "nohup": {}, "setsid": {}, "exec": {}, "command": {},
	"sshpass": {"-p": true, "-f": true, "-d": true, "-P": true},
	// cmd /c and /k run the rest of the line; cmd options start with "/".
	"cmd": {}, "cmd.exe": {},
}

// unwrapCommand returns the command a launcher runs (`env X=1 go test`,
// `timeout 60 go test`, `xargs rm`). A launcher with nothing to launch, or
// `command -v` lookups, is returned unchanged.
func unwrapCommand(args []string) []string {
	for len(args) > 1 {
		name := strings.ToLower(filepath.Base(args[0]))
		valueFlags, ok := launcherValueFlags[name]
		if !ok {
			return args
		}
		if name == "command" && (containsArg(args, "-v") || containsArg(args, "-V")) {
			return args
		}
		i := 1
		for i < len(args) {
			a := args[i]
			switch {
			case a == "--":
				i++
			case strings.HasPrefix(a, "-") && len(a) > 1:
				i++
				if valueFlags[a] && i < len(args) {
					i++
				}
				continue
			case (name == "cmd" || name == "cmd.exe") && len(a) == 2 && a[0] == '/':
				i++
				continue
			case name == "env" && strings.Contains(a, "="):
				i++
				continue
			case name == "timeout" && a != "" && (a[0] >= '0' && a[0] <= '9'):
				i++
			}
			break
		}
		if i >= len(args) {
			return args
		}
		args = args[i:]
	}
	return args
}

// hasShortFlag reports whether a single-dash option cluster (`-n`, `-ni`,
// `-i.bak`) sets the given letter. Long options and operands never match.
func hasShortFlag(args []string, letter byte) bool {
	for _, a := range args[1:] {
		if len(a) < 2 || a[0] != '-' || a[1] == '-' {
			continue
		}
		if strings.IndexByte(a[1:], letter) >= 0 {
			return true
		}
	}
	return false
}

func collectAllArgs(stmts []*syntax.CallExpr) []string {
	var all []string
	for _, stmt := range stmts {
		for _, w := range stmt.Args {
			all = append(all, resolveWord(w))
		}
	}
	return all
}

func hasRecursiveFlag(args []string) bool {
	return containsArg(args, "--recursive") || hasShortFlag(args, 'r') || hasShortFlag(args, 'R')
}

func hasArgPrefix(args []string, prefix string) bool {
	for _, a := range args {
		if strings.HasPrefix(a, prefix) {
			return true
		}
	}
	return false
}

func containsFlag(args []string, flag string) bool {
	return slices.Contains(args, flag)
}

func containsArg(args []string, arg string) bool {
	return slices.Contains(args, arg)
}

func hasAnyArg(args []string, targets ...string) bool {
	for _, a := range args {
		if slices.Contains(targets, a) {
			return true
		}
	}
	return false
}

// classifyFind treats find as a read unless it deletes, writes a listing to
// a file, or runs commands; an -exec command is judged like any other.
func classifyFind(args []string, res *CommandSafetyResult, scope callScope) *CommandSafetyResult {
	worst := &CommandSafetyResult{BaseCommand: args[0], Risk: RiskSafe}
	for i := 1; i < len(args); i++ {
		switch args[i] {
		case "-delete":
			worst = &CommandSafetyResult{BaseCommand: args[0], Risk: RiskDestructive, Reason: "find -delete removes every match"}
		case "-fprint", "-fprint0", "-fprintf", "-fls":
			if riskRank(worst.Risk) < riskRank(RiskProjectWrite) {
				worst = &CommandSafetyResult{BaseCommand: args[0], Risk: RiskProjectWrite, Reason: "find writes a listing file"}
			}
		case "-exec", "-execdir", "-ok", "-okdir":
			end := i + 1
			for end < len(args) && args[end] != ";" && args[end] != "+" {
				end++
			}
			if end > i+1 {
				if scope.depth >= maxScriptDepth {
					res.Risk, res.Reason = RiskUnknown, tooManyShells
					return res
				}
				scope.depth++
				verdict := classifyCall(shellCall{args: args[i+1 : end]}, scope)
				scope.depth--
				if riskRank(verdict.Risk) > riskRank(worst.Risk) {
					worst = verdict
				}
			}
			i = end
		}
	}
	res.Risk, res.Reason = worst.Risk, worst.Reason
	if worst.BaseCommand != args[0] {
		res.BaseCommand = worst.BaseCommand
	}
	return res
}

// diskListArgs make swapon only show the swap areas; so does no argument.
var diskListArgs = map[string]bool{
	"-s": true, "--summary": true, "--show": true, "--noheadings": true, "--raw": true, "--bytes": true,
	"-h": true, "--help": true, "-V": true, "--version": true,
}

// listsDisks reports a partition program that only prints tables.
func listsDisks(name string, args []string) bool {
	if len(args) == 0 {
		return false // it asks for commands
	}
	switch name {
	case "fdisk", "gdisk":
		return args[0] == "-l" || args[0] == "--list"
	case "sfdisk":
		return slices.Contains([]string{"-l", "--list", "-d", "--dump", "-J", "--json", "-F", "--list-free"}, args[0])
	case "parted":
		return slices.ContainsFunc(args, func(arg string) bool { return arg == "-l" || arg == "--list" }) &&
			onlyArgs(args, map[string]bool{"-l": true, "--list": true, "-s": true, "--script": true, "-m": true, "--machine": true})
	}
	return false
}

// onlyArgs reports arguments that are all in allowed. Options that take a value
// with "=" are looked up without it.
func onlyArgs(args []string, allowed map[string]bool) bool {
	return !slices.ContainsFunc(args, func(arg string) bool {
		name, _, _ := strings.Cut(arg, "=")
		return !allowed[name]
	})
}

func classifyRm(args []string, res *CommandSafetyResult) *CommandSafetyResult {
	isRec := hasRecursiveFlag(args)
	if res.TargetsSystem && isRec {
		res.Risk = RiskBlocked
		res.Reason = fmt.Sprintf("Recursive deletion of system paths: %s", strings.Join(res.AffectedPaths, ", "))
		res.Suggestion = "Target specific files instead of using -r on system paths"
		return res
	}
	if isRec {
		res.Risk = RiskDestructive
		res.Reason = "Recursive deletion — can remove many files at once"
		return res
	}
	if res.TargetsSystem {
		res.Risk = RiskDestructive
		res.Reason = "Deleting system files"
		return res
	}
	res.Risk = RiskProjectWrite
	res.Reason = "File deletion"
	return res
}
