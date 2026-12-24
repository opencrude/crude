package safety

import (
	"fmt"
	"slices"
	"strings"

	"crude/types/setting"
)

// The tools below have many subcommands. Each classifier names the
// subcommands it knows. A subcommand it does not know is unknown, never safe:
// aliases, plugins and new releases can do anything.

// gitOptionValues are Git's global options that take the next argument.
var gitOptionValues = map[string]bool{"-C": true, "-c": true, "--git-dir": true, "--work-tree": true, "--namespace": true, "--super-prefix": true, "--config-env": true}

// gitReads are Git subcommands that only read the repository or a remote.
var gitReads = map[string]bool{
	"status": true, "log": true, "diff": true, "show": true, "rev-parse": true, "rev-list": true,
	"ls-files": true, "ls-tree": true, "ls-remote": true, "cat-file": true, "blame": true, "annotate": true,
	"grep": true, "describe": true, "shortlog": true, "merge-base": true, "for-each-ref": true, "name-rev": true,
	"show-ref": true, "show-branch": true, "check-ignore": true, "check-attr": true, "check-ref-format": true,
	"count-objects": true, "var": true, "version": true, "help": true, "whatchanged": true, "range-diff": true,
	"cherry": true, "verify-commit": true, "verify-tag": true, "fsck": true, "diff-tree": true, "diff-index": true,
	"diff-files": true, "request-pull": true, "get-tar-commit-id": true, "check-mailmap": true,
}

// gitWrites change only the local repository and can be undone with Git.
var gitWrites = map[string]bool{
	"add": true, "rm": true, "mv": true, "commit": true, "rebase": true, "cherry-pick": true, "merge": true,
	"switch": true, "bisect": true, "revert": true, "am": true, "apply": true, "init": true, "notes": true,
	"sparse-checkout": true, "format-patch": true, "bundle": true, "gc": true, "repack": true, "pack-refs": true,
	"commit-tree": true, "update-index": true, "write-tree": true, "read-tree": true, "mktag": true, "mktree": true,
	"hash-object": true, "symbolic-ref": true, "checkout-index": true, "merge-file": true, "rerere": true,
}

// gitSubcommand returns the Git subcommand and its arguments.
func gitSubcommand(args []string) (string, []string) {
	for i := 1; i < len(args); i++ {
		a := args[i]
		if gitOptionValues[a] {
			i++
			continue
		}
		if strings.HasPrefix(a, "-") {
			continue
		}
		return a, args[i+1:]
	}
	return "", nil
}

// gitCommits are Git subcommands that add commits to a branch or rewrite them.
var gitCommits = map[string]bool{
	"commit": true, "commit-tree": true, "merge": true, "rebase": true, "cherry-pick": true, "revert": true, "am": true,
}

// decideGit gives a commit or a push to whom the settings name. A block here
// is a hard block: no command rule or approval changes it.
func (policy CommandPolicy) decideGit(args []string, res *CommandSafetyResult) *CommandSafetyResult {
	sub, rest := gitSubcommand(args)
	access, action := setting.AgentGitUsual, ""
	switch {
	case sub == "push" || sub == "send-pack":
		access, action = policy.Pushes, "push"
	case gitCommits[sub] && !hasAnyArg(rest, "--abort", "--quit"):
		access, action = policy.Commits, "commit"
	}
	switch setting.AgentGitOrDefault(access) {
	case setting.AgentGitNever:
		reason, suggestion := GitRefusal(action)
		rated(res, RiskBlocked, reason)
		res.Suggestion = suggestion
	case setting.AgentGitAsk:
		res.PersonDecides = true
		reason := "Your Git settings let you decide when an agent wants to " + action + "."
		if res.Risk == RiskDestructive {
			reason = res.Reason + ". " + reason
		}
		res.Reason = reason
	}
	return res
}

// GitRefusal says that the Git settings do not let agents commit or push, and
// what the agent does instead.
func GitRefusal(action string) (reason, suggestion string) {
	return "The Git settings do not let agents " + action + ".", "Leave the work in place and tell the user what there is to " + action + "."
}

// positional returns the arguments that are not options.
func positional(args []string) []string {
	var out []string
	for _, a := range args {
		if !strings.HasPrefix(a, "-") {
			out = append(out, a)
		}
	}
	return out
}

func rated(res *CommandSafetyResult, risk CommandRisk, reason string) *CommandSafetyResult {
	res.Risk = risk
	res.Reason = reason
	return res
}

func classifyGit(args []string, res *CommandSafetyResult) *CommandSafetyResult {
	sub, rest := gitSubcommand(args)
	words := positional(rest)
	switch {
	case sub == "" || gitReads[sub]:
		return rated(res, RiskSafe, "")
	case gitWrites[sub]:
		return rated(res, RiskProjectWrite, "Git write operation")
	}
	switch sub {
	case "push":
		for _, a := range rest {
			switch {
			case a == "--force" || a == "-f" || a == "--force-with-lease" || strings.HasPrefix(a, "--force-with-lease=") || a == "--mirror":
				return rated(res, RiskDestructive, "Force push can overwrite remote history")
			case a == "--delete" || a == "-d" || a == "--prune":
				return rated(res, RiskDestructive, "Deletes branches or tags on the remote")
			}
		}
		for _, w := range words[min(1, len(words)):] {
			if strings.HasPrefix(w, "+") {
				return rated(res, RiskDestructive, "Force push can overwrite remote history")
			}
			if strings.HasPrefix(w, ":") {
				return rated(res, RiskDestructive, "Deletes branches or tags on the remote")
			}
		}
		return rated(res, RiskNetwork, "Remote git operation")
	case "fetch", "pull", "clone":
		return rated(res, RiskNetwork, "Remote git operation")
	case "reset":
		for _, a := range rest {
			if a == "--hard" || a == "--merge" || a == "--keep" {
				return rated(res, RiskDestructive, fmt.Sprintf("Git reset %s discards uncommitted changes irreversibly", a))
			}
		}
		return rated(res, RiskProjectWrite, "Git write operation")
	case "clean":
		if containsArg(rest, "-n") || containsArg(rest, "--dry-run") {
			return rated(res, RiskSafe, "Git clean dry run")
		}
		return rated(res, RiskDestructive, "Git clean removes untracked files — changes cannot be recovered")
	case "checkout":
		for _, a := range rest {
			if a == "--" || a == "." || strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--") && strings.ContainsRune(a, 'f') || a == "--force" {
				return rated(res, RiskDestructive, "Checkout can discard uncommitted changes")
			}
		}
		return rated(res, RiskProjectWrite, "Git write operation")
	case "restore":
		if containsArg(rest, "--staged") || containsArg(rest, "-S") {
			if !containsArg(rest, "--worktree") && !containsArg(rest, "-W") {
				return rated(res, RiskProjectWrite, "Git write operation")
			}
		}
		return rated(res, RiskDestructive, "Git restore discards uncommitted changes in the named files")
	case "branch":
		switch {
		case containsArg(rest, "-D") || (containsArg(rest, "-d") || containsArg(rest, "--delete")) && (containsArg(rest, "-f") || containsArg(rest, "--force")):
			return rated(res, RiskDestructive, "Deletes a branch even if it is not merged")
		case hasAnyArg(rest, "-d", "--delete", "-m", "-M", "--move", "-c", "-C", "--copy", "-u", "--unset-upstream", "--edit-description", "-f", "--force") || hasArgPrefix(rest, "--set-upstream-to") || hasArgPrefix(rest, "-u"):
			return rated(res, RiskProjectWrite, "Git write operation")
		case len(words) == 0 || hasAnyArg(rest, "-l", "--list", "-a", "--all", "-r", "--remotes", "--show-current", "-v", "-vv", "--contains", "--no-contains", "--merged", "--no-merged", "--points-at"):
			return rated(res, RiskSafe, "")
		}
		return rated(res, RiskProjectWrite, "Git write operation")
	case "tag":
		if hasAnyArg(rest, "-d", "--delete") {
			return rated(res, RiskProjectWrite, "Deletes a local tag")
		}
		if len(words) == 0 || hasAnyArg(rest, "-l", "--list", "--contains", "--no-contains", "--merged", "--no-merged", "--points-at") || hasArgPrefix(rest, "-n") {
			return rated(res, RiskSafe, "")
		}
		return rated(res, RiskProjectWrite, "Git write operation")
	case "remote":
		if len(words) == 0 || words[0] == "show" || words[0] == "get-url" {
			return rated(res, RiskSafe, "")
		}
		if words[0] == "update" || words[0] == "prune" {
			return rated(res, RiskNetwork, "Remote git operation")
		}
		return rated(res, RiskProjectWrite, "Changes the repository's remotes")
	case "config":
		return classifyGitConfig(rest, words, res)
	case "stash":
		if len(words) > 0 && (words[0] == "list" || words[0] == "show") {
			return rated(res, RiskSafe, "")
		}
		if len(words) > 0 && (words[0] == "drop" || words[0] == "clear") {
			return rated(res, RiskDestructive, "Deletes stashed changes")
		}
		return rated(res, RiskProjectWrite, "Git write operation")
	case "worktree":
		if len(words) > 0 && words[0] == "list" {
			return rated(res, RiskSafe, "")
		}
		if len(words) > 0 && words[0] == "remove" && (containsArg(rest, "-f") || containsArg(rest, "--force")) {
			return rated(res, RiskDestructive, "Removes a worktree with uncommitted changes")
		}
		return rated(res, RiskProjectWrite, "Git write operation")
	case "reflog":
		if len(words) > 0 && (words[0] == "expire" || words[0] == "delete") {
			return rated(res, RiskDestructive, "Deletes reflog entries that may be the only way to recover work")
		}
		return rated(res, RiskSafe, "")
	case "prune", "filter-branch", "filter-repo", "replace":
		return rated(res, RiskDestructive, fmt.Sprintf("git %s rewrites or deletes repository history", sub))
	case "update-ref":
		if containsArg(rest, "-d") {
			return rated(res, RiskDestructive, "Deletes a Git reference")
		}
		return rated(res, RiskProjectWrite, "Git write operation")
	case "archive":
		if hasArgPrefix(rest, "-o") || hasArgPrefix(rest, "--output") {
			return rated(res, RiskProjectWrite, "Writes an archive file")
		}
		return rated(res, RiskSafe, "")
	case "submodule":
		if len(words) == 0 || words[0] == "status" || words[0] == "summary" {
			return rated(res, RiskSafe, "")
		}
		if words[0] == "foreach" {
			return runsCode(res, "Runs a command in every Git submodule.")
		}
		return rated(res, RiskNetwork, "Remote git operation")
	case "credential", "credential-store", "credential-cache", "credential-manager":
		return rated(res, RiskDestructive, "Reads or stores Git credentials")
	case "send-email":
		return rated(res, RiskNetwork, "Sends email")
	}
	res.Risk = RiskUnknown
	res.Reason = fmt.Sprintf("Runs git %s. Crude cannot check what it does.", sub)
	return res
}

// classifyGitConfig separates reading Git settings from changing them.
// Settings outside the repository apply to every repository of the user.
func classifyGitConfig(rest, words []string, res *CommandSafetyResult) *CommandSafetyResult {
	if len(words) > 0 {
		switch words[0] {
		case "get", "list":
			return rated(res, RiskSafe, "")
		}
	}
	reads := []string{"--get", "--get-all", "--get-regexp", "--get-urlmatch", "-l", "--list", "--get-color", "--get-colorbool"}
	writes := []string{"--unset", "--unset-all", "--add", "--replace-all", "--rename-section", "--remove-section", "-e", "--edit"}
	write := hasAnyArg(rest, writes...) || len(words) > 0 && (words[0] == "set" || words[0] == "unset" || words[0] == "edit" || words[0] == "rename-section" || words[0] == "remove-section")
	if !write && (hasAnyArg(rest, reads...) || len(words) <= 1) {
		return rated(res, RiskSafe, "")
	}
	if hasAnyArg(rest, "--global", "--system") || hasArgPrefix(rest, "--file") || containsArg(rest, "-f") {
		return rated(res, RiskDestructive, "Changes Git settings outside this repository")
	}
	return rated(res, RiskProjectWrite, "Changes this repository's Git settings")
}

// npmReads only show information.
var npmReads = map[string]bool{
	"ls": true, "list": true, "ll": true, "la": true, "view": true, "info": true, "show": true, "v": true,
	"outdated": true, "root": true, "prefix": true, "bin": true, "help": true, "help-search": true, "search": true,
	"s": true, "se": true, "find": true, "explain": true, "why": true, "doctor": true, "ping": true, "whoami": true,
	"fund": true, "query": true, "get": true, "sbom": true,
	// Project scripts and tests run the project's own code, like go test.
	"run": true, "run-script": true, "rum": true, "urn": true, "test": true, "t": true, "tst": true,
	"start": true, "stop": true, "restart": true,
}

// npmInstalls download packages into the project.
var npmInstalls = map[string]bool{
	"install": true, "i": true, "in": true, "add": true, "isntall": true, "ci": true, "clean-install": true,
	"install-test": true, "it": true, "install-ci-test": true, "cit": true, "uninstall": true, "remove": true,
	"rm": true, "r": true, "un": true, "unlink": true, "update": true, "up": true, "upgrade": true, "udpate": true,
	"dedupe": true, "ddp": true, "prune": true, "rebuild": true, "rb": true, "link": true, "ln": true,
}

// npmRegistryChanges publish or change packages and accounts in the registry.
var npmRegistryChanges = map[string]bool{
	"publish": true, "unpublish": true, "deprecate": true, "undeprecate": true, "owner": true, "author": true,
	"access": true, "team": true, "token": true, "adduser": true, "add-user": true, "login": true, "logout": true,
	"star": true, "unstar": true, "dist-tag": true, "dist-tags": true, "org": true, "hook": true, "profile": true,
	"trust": true,
}

func classifyNpm(args []string, res *CommandSafetyResult) *CommandSafetyResult {
	words := positional(args[1:])
	if len(words) == 0 || versionOnly(args) {
		return rated(res, RiskSafe, "")
	}
	sub := words[0]
	switch {
	case npmReads[sub]:
		return rated(res, RiskSafe, "")
	case npmInstalls[sub]:
		return rated(res, RiskNetwork, "Installing/updating npm packages")
	case npmRegistryChanges[sub]:
		return rated(res, RiskDestructive, "Publishes or changes a package or account in the npm registry")
	case sub == "exec" || sub == "x":
		return runsCode(res, "Downloads and runs a package with npm exec.")
	case sub == "audit":
		if slices.Contains(words, "fix") {
			return rated(res, RiskNetwork, "Installing/updating npm packages")
		}
		return rated(res, RiskSafe, "")
	case sub == "config" || sub == "c":
		if len(words) > 1 && (words[1] == "get" || words[1] == "list" || words[1] == "ls") {
			return rated(res, RiskSafe, "")
		}
		return rated(res, RiskProjectWrite, "Changes npm settings")
	case sub == "cache":
		if len(words) > 1 && (words[1] == "ls" || words[1] == "verify") {
			return rated(res, RiskSafe, "")
		}
		return rated(res, RiskProjectWrite, "Changes the npm cache")
	case sub == "pack":
		if containsArg(args, "--dry-run") {
			return rated(res, RiskSafe, "")
		}
		return rated(res, RiskProjectWrite, "Writes a package file")
	case sub == "version" || sub == "init" || sub == "create" || sub == "pkg" || sub == "set":
		return rated(res, RiskProjectWrite, "Changes the package files")
	}
	res.Risk = RiskUnknown
	res.Reason = fmt.Sprintf("Runs npm %s. Crude cannot check what it does.", sub)
	return res
}

func classifyPip(args []string, res *CommandSafetyResult) *CommandSafetyResult {
	words := positional(args[1:])
	if len(words) == 0 || versionOnly(args) || containsArg(args, "-V") {
		return rated(res, RiskSafe, "")
	}
	switch sub := words[0]; sub {
	case "install", "uninstall", "download", "wheel":
		return rated(res, RiskNetwork, "Python package operation")
	case "list", "show", "freeze", "check", "help", "search", "index", "inspect", "debug", "hash":
		return rated(res, RiskSafe, "")
	case "config", "cache":
		if len(words) > 1 && (words[1] == "list" || words[1] == "get" || words[1] == "debug" || words[1] == "dir" || words[1] == "info") {
			return rated(res, RiskSafe, "")
		}
		return rated(res, RiskProjectWrite, fmt.Sprintf("Changes pip's %s", sub))
	default:
		res.Risk = RiskUnknown
		res.Reason = fmt.Sprintf("Runs pip %s. Crude cannot check what it does.", sub)
		return res
	}
}

func classifyGo(args []string, res *CommandSafetyResult) *CommandSafetyResult {
	words := positional(args[1:])
	if len(words) == 0 || versionOnly(args) {
		return rated(res, RiskSafe, "")
	}
	switch sub := words[0]; sub {
	case "install", "get", "mod":
		return rated(res, RiskNetwork, "Go package/module operation")
	// Building, testing and running use the project's own code.
	case "build", "test", "vet", "list", "version", "doc", "tool", "run", "help", "bug":
		return rated(res, RiskSafe, "")
	case "env":
		if hasAnyArg(args, "-w", "-u") {
			return rated(res, RiskProjectWrite, "Changes Go settings for the user")
		}
		return rated(res, RiskSafe, "")
	case "fmt", "fix", "clean", "work", "telemetry":
		return rated(res, RiskProjectWrite, fmt.Sprintf("go %s changes files or settings", sub))
	case "generate":
		return runsCode(res, "Runs the commands in the project's go:generate lines.")
	default:
		res.Risk = RiskUnknown
		res.Reason = fmt.Sprintf("Runs go %s. Crude cannot check what it does.", sub)
		return res
	}
}

func classifyCargo(args []string, res *CommandSafetyResult) *CommandSafetyResult {
	words := positional(args[1:])
	if len(words) == 0 || versionOnly(args) {
		return rated(res, RiskSafe, "")
	}
	switch sub := words[0]; sub {
	case "publish", "yank", "owner", "login", "logout":
		return rated(res, RiskDestructive, "Publishes or changes a crate or account in the registry")
	case "install", "uninstall", "update", "fetch", "add", "remove", "generate-lockfile", "vendor":
		return rated(res, RiskNetwork, "Cargo package operation")
	case "build", "b", "check", "c", "test", "t", "run", "r", "bench", "doc", "d", "tree", "metadata",
		"version", "help", "search", "clippy", "locate-project", "pkgid", "verify-project", "read-manifest", "report":
		return rated(res, RiskSafe, "")
	case "fmt", "fix", "clean", "new", "init", "package":
		return rated(res, RiskProjectWrite, fmt.Sprintf("cargo %s changes project files", sub))
	default:
		res.Risk = RiskUnknown
		res.Reason = fmt.Sprintf("Runs cargo %s. Crude cannot check what it does.", sub)
		return res
	}
}
