package shellparse

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestParseStopsAtDeepNesting(t *testing.T) {
	for _, part := range []string{"(", "$(", "${a:-", "<(", "$(("} {
		if _, err := Parse(strings.Repeat(part, 1<<18)); !errors.Is(err, ErrTooDeep) {
			t.Errorf("%s: %v", part, err)
		}
	}
	if _, err := Parse("echo '" + strings.Repeat("((((", 20000) + "'"); err != nil {
		t.Errorf("quoted brackets: %v", err)
	}
	if file, err := Parse("a | b; (c)"); err != nil || len(file.Stmts) != 2 {
		t.Errorf("an ordinary line: %v", err)
	}
}

func TestArgvReadsOnePlainCommand(t *testing.T) {
	for line, want := range map[string][]string{
		`"C:\\Program Files\\PowerShell\\7\\pwsh.exe" -Command 'pwd; ls -la'`: {`C:\Program Files\PowerShell\7\pwsh.exe`, "-Command", "pwd; ls -la"},
		`C:\Windows\System32\cmd.exe /c dir`:                                  {`C:\Windows\System32\cmd.exe`, "/c", "dir"},
		`bash -lc "echo \"\$HOME\" 'a'"`:                                      {"bash", "-lc", `echo "$HOME" 'a'`},
		`bash -lc 'it'"'"'s'`:                                                 {"bash", "-lc", "it's"},
		`bash -c "echo $HOME"`:                                                nil,
		`bash -c 'a' && rm b`:                                                 nil,
		`bash -c 'a' > out`:                                                   nil,
		`X=1 bash -c 'a'`:                                                     nil,
		`(bash`:                                                               nil,
	} {
		got, ok := Argv(line)
		if ok != (want != nil) || !slices.Equal(got, want) {
			t.Errorf("%s: %q %v", line, got, ok)
		}
	}
}
