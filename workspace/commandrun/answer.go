package commandrun

import (
	"path/filepath"
	"slices"
	"strings"

	"mvdan.cc/sh/v3/syntax"

	"crude/internal/shellparse"
)

// Some programs answer a question with their exit code: grep found nothing, a
// service is inactive. That is a result, not a failure. exitAnswers has their
// codes, by program and, where only some subcommands ask, by subcommand.
var exitAnswers = map[string][]int{
	"grep": {1}, "egrep": {1}, "fgrep": {1}, "zgrep": {1}, "rg": {1}, "ag": {1},
	"diff": {1}, "cmp": {1}, "colordiff": {1},
	"pgrep": {1}, "pidof": {1}, "which": {1}, "command": {1}, "type": {1}, "hash": {1},
	"test": {1}, "[": {1}, "expr": {1},
	"git check-ignore": {1}, "git diff": {1}, "git grep": {1}, "git show-ref": {1}, "git merge-base": {1}, "git config": {1},
	"systemctl is-active": {1, 2, 3, 4}, "systemctl is-enabled": {1, 4}, "systemctl is-failed": {1},
	"systemctl is-system-running": {1}, "systemctl status": {1, 2, 3},
}

// answers reports that code is what the last command of a bash line said, not
// that something failed. It is false when another command can have ended the
// line. quiet says that the line wrote nothing: the commands before && say why
// they fail.
func answers(line string, code int, quiet bool) bool {
	if code <= 0 || code > 4 || strings.Contains(line, "pipefail") || strings.Contains(line, "set -e") {
		return false
	}
	file, err := shellparse.Parse(line)
	if err != nil || len(file.Stmts) == 0 {
		return false
	}
	for stmt := file.Stmts[len(file.Stmts)-1]; !stmt.Background && !stmt.Negated; {
		switch cmd := stmt.Cmd.(type) {
		case *syntax.BinaryCmd:
			if cmd.Op == syntax.AndStmt && !quiet {
				return false
			}
			stmt = cmd.Y
		case *syntax.TestClause:
			return code == 1
		case *syntax.CallExpr:
			return programAnswers(cmd.Args, code)
		default:
			return false
		}
	}
	return false
}

func programAnswers(args []*syntax.Word, code int) bool {
	if len(args) == 0 {
		return false
	}
	name := filepath.Base(args[0].Lit())
	codes := exitAnswers[name]
	for _, arg := range args[1:] {
		if word := arg.Lit(); word != "" && !strings.HasPrefix(word, "-") {
			codes = append(codes, exitAnswers[name+" "+word]...)
			break
		}
	}
	return slices.Contains(codes, code)
}
