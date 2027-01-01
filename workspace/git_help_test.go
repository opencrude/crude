package workspace

import (
	"testing"

	"crude/workspace/gitrepo"
)

func TestConflictSuggestionsRequireExactlyOneKnownChoicePerRegion(t *testing.T) {
	picks, err := gitSuggestedChoices(`["incoming","undecided","current","both"]`, 4)
	if err != nil || picks[0] != gitrepo.ChooseIncoming || picks[1] != gitrepo.ChooseNone || picks[2] != gitrepo.ChooseCurrent || picks[3] != gitrepo.ChooseBoth {
		t.Fatalf("%v: %v", picks, err)
	}
	for _, raw := range []string{`["both"]`, `["run","both"]`, `["incoming",null]`, `[]`, `["current","both"] extra`} {
		if got, err := gitSuggestedChoices(raw, 2); err == nil || got != nil {
			t.Fatalf("accepted %s", raw)
		}
	}
}
