package commandrun

import (
	"runtime"
	"strings"
	"testing"

	"crude/types/command"
)

func TestExitCodeThatAnswersIsNotAFailure(t *testing.T) {
	for _, c := range []struct {
		line  string
		code  int
		quiet bool
		want  bool
	}{
		{"date; systemctl is-active systemd-oomd", 4, false, true},
		{"systemctl --user is-active crude", 3, false, true},
		{"systemctl restart crude", 1, false, false},
		{"grep needle file", 1, true, true},
		{"grep needle missing", 2, false, false},
		{"cat log | grep needle", 1, true, true},
		{"cd src && rg needle", 1, true, true},
		{"cd missing && rg needle", 1, false, false},
		{"make || diff a b", 1, false, true},
		{"[[ -f go.mod ]]", 1, true, true},
		{"[ -f go.mod ]", 1, true, true},
		{"/usr/bin/git -C . check-ignore x", 1, true, false}, // the option value hides the subcommand
		{"git check-ignore x", 1, true, true},
		{"git push", 1, false, false},
		{"grep needle file; go test ./...", 1, false, false},
		{"set -o pipefail; false | grep x", 1, true, false},
		{"set -e; make; grep x y", 1, true, false},
		{"! grep x y", 1, true, false},
		{"if grep x y; then false; fi", 1, true, false},
		{strings.Repeat("$(", 1<<18), 1, true, false},
	} {
		if got := answers(c.line, c.code, c.quiet); got != c.want {
			t.Errorf("%.60s with code %d: got %v", c.line, c.code, got)
		}
	}
}

// The job completes and still says the code.
func TestCommandThatAnswersCompletes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs a POSIX shell")
	}
	m := New()
	t.Cleanup(m.CloseAndWait)
	for line, want := range map[string]command.Status{
		"printf 'a\\n' | grep b": command.Completed,
		"exit 1":                 command.Failed,
	} {
		info, err := m.Start("answer-"+string(want), line, t.TempDir(), 0)
		if err != nil {
			t.Fatal(err)
		}
		got := waitAsyncCommand(t, m, info.Handle)
		if got.Status != want || got.ExitCode != 1 {
			t.Errorf("%s: %s with code %d and error %q, want %s", line, got.Status, got.ExitCode, got.Error, want)
		}
	}
}
