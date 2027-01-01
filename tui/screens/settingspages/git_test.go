package settingspages

import (
	"encoding/json"
	"reflect"
	"testing"

	"crude/tui/theme"
	"crude/types/setting"
)

func TestGitPageStoresOnlyChanges(t *testing.T) {
	model := New(theme.DefaultDark(), setting.App{}, nil)
	if got := model.AppSettings(); !reflect.DeepEqual(got.Git, setting.Git{}) || got.Safety.AgentCommits != "" || got.Safety.AgentPushes != "" || model.hasUnsavedPreferences() {
		t.Fatalf("an untouched page stores %+v", got.Git)
	}
}

func TestGitPageRoundTrip(t *testing.T) {
	base := setting.App{}
	base.Git.Excluded = map[string]bool{"vendor/lib": true}
	model := New(theme.DefaultDark(), base, nil)
	for id, value := range map[string]string{
		fieldGitFetch: "0", fieldGitPull: setting.GitPullRebase, fieldGitMessages: setting.GitMessagesConventional, fieldGitRules: "Write in German.",
		fieldGitSignOff: "on", fieldGitFormat: "on", fieldGitCommits: setting.AgentGitAsk, fieldGitPushes: setting.AgentGitNever, fieldLFSConfirm: "off",
	} {
		model.SetValueForTest(catGit, id, value)
	}
	got := model.AppSettings()
	if got.Git.FetchMinutesOrDefault() != 0 || got.Git.Pull != setting.GitPullRebase || got.Git.CommitMessages != setting.GitMessagesConventional || got.Git.MessageRules != "Write in German." || !got.Git.SignOffOrDefault() || got.Git.FormatBeforeCommit == nil || !*got.Git.FormatBeforeCommit ||
		got.Safety.AgentCommits != setting.AgentGitAsk || got.Safety.AgentPushes != setting.AgentGitNever || !got.UI.SkipLFSTrackConfirmation || !got.Git.Excluded["vendor/lib"] {
		data, _ := json.Marshal(got.Git)
		t.Fatalf("the page gave %s %q %q", data, got.Safety.AgentCommits, got.Safety.AgentPushes)
	}

	// Back to the default is a choice of its own: a workspace can differ from
	// an application that rebases.
	again := New(theme.DefaultDark(), got, nil)
	again.SetValueForTest(catGit, fieldGitPull, setting.GitPullMerge)
	again.SetValueForTest(catGit, fieldGitPushes, setting.AgentGitUsual)
	if got := again.AppSettings(); got.Git.Pull != setting.GitPullMerge || got.Safety.AgentPushes != setting.AgentGitUsual {
		t.Fatalf("the default is %q %q", got.Git.Pull, got.Safety.AgentPushes)
	}
}

// A time that is not in the list, such as one from an agent, stays.
func TestGitPageKeepsAnotherFetchTime(t *testing.T) {
	minutes, base := 7, setting.App{}
	base.Git.FetchMinutes = &minutes
	model := New(theme.DefaultDark(), base, nil)
	if got := model.AppSettings().Git.FetchMinutesOrDefault(); got != 7 || model.value(catGit, fieldGitFetch) != "7" {
		t.Fatalf("the time became %d", got)
	}
}

func TestGitPageOwnsItsSettings(t *testing.T) {
	for stored, page := range map[string]int{
		`{"git":{"pull":"rebase"}}`:                   catGit,
		`{"safety":{"agent_pushes":"never"}}`:         catGit,
		`{"safety":{"confirm_at":"network"}}`:         catSafety,
		`{"ui":{"attachment_open":"crude"}}`:          catUI,
		`{"ui":{"skip_lfs_track_confirmation":true}}`: catGit,
		`{"git":{"excluded":{"vendor/lib":true}}}`:    -1,
	} {
		model := New(theme.DefaultDark(), setting.App{}, nil)
		if err := json.Unmarshal([]byte(stored), &model.storedOverrides); err != nil {
			t.Fatal(err)
		}
		for _, candidate := range []int{catGit, catSafety, catUI, catNotifications} {
			if got := model.workspaceOverridesPage(candidate); got != (candidate == page) {
				t.Errorf("%s marks page %d: %v", stored, candidate, got)
			}
		}
	}
}
