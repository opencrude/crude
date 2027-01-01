package settingspages

import (
	"slices"
	"strconv"

	"crude/tui/ui"
	"crude/types/setting"
)

// The Git page has the choices of setting.Git, who decides about the commits
// and pushes of agents (setting.Safety), and when Crude asks about Git LFS.
const (
	fieldGitFetch    = "git-fetch"
	fieldGitPull     = "git-pull"
	fieldGitMessages = "git-messages"
	fieldGitRules    = "git-message-rules"
	fieldGitFormat   = "git-format"
	fieldGitSignOff  = "git-sign-off"
	fieldGitCommits  = "git-agent-commits"
	fieldGitPushes   = "git-agent-pushes"
	fieldLFSConfirm  = "lfs-track-confirm"
)

// gitFetchTimes are the times between background fetches, in minutes.
var gitFetchTimes = []struct {
	minutes int
	label   string
}{{0, "Never"}, {setting.GitFetchDefault, "Every 3 minutes"}, {10, "Every 10 minutes"}, {30, "Every 30 minutes"}, {60, "Every hour"}}

func (m *Model) buildGitForm(current setting.App) *ui.FormModel {
	git, safety := current.Git, current.Safety
	rules := ui.TextAreaFieldState(fieldGitRules, "Your rules for messages", git.MessageRules, "Errand follows them, for example: Write in German. Start with the ticket number.")
	rules.Rows = 3
	who := func(id, label, value, description string) *ui.FieldState {
		return ui.SegmentedFieldState(id, label, []ui.FormOption{
			{ID: setting.AgentGitUsual, Label: "As usual"},
			{ID: setting.AgentGitAsk, Label: "Ask me"},
			{ID: setting.AgentGitNever, Label: "Never"},
		}, setting.AgentGitOrDefault(value), description)
	}
	return formModel(
		ui.SeparatorFieldState("git-sync", "New commits"),
		gitFetchField(git.FetchMinutesOrDefault()),
		ui.SegmentedFieldState(fieldGitPull, "When you pull", []ui.FormOption{
			{ID: setting.GitPullMerge, Label: "Merge"},
			{ID: setting.GitPullRebase, Label: "Rebase"},
			{ID: setting.GitPullFastForward, Label: "Fast-forward only"},
		}, git.PullOrDefault(), "Merge joins both sides. Rebase puts your commits after the new ones. Fast-forward only stops when both sides have new commits."),
		ui.SeparatorFieldState("git-commits", "Your commits"),
		ui.SegmentedFieldState(fieldGitMessages, "Written messages", []ui.FormOption{
			{ID: setting.GitMessagesRecent, Label: "Like recent ones"},
			{ID: setting.GitMessagesConventional, Label: "Conventional"},
			{ID: setting.GitMessagesSubject, Label: "One line"},
		}, git.CommitMessagesOrDefault(), "How Errand writes a commit message for you. Conventional starts with a type, for example fix: or feat:."),
		rules,
		ui.BoolFieldState(fieldGitFormat, "Format before commit", git.FormatBeforeCommit != nil && *git.FormatBeforeCommit, "Format selected saved files. Review any changes before you commit."),
		ui.BoolFieldState(fieldGitSignOff, "Sign off", git.SignOffOrDefault(), "Add a Signed-off-by line with your name to each commit."),
		m.lfsConfirmField(current.UI),
		ui.SeparatorFieldState("git-agents", "Agents"),
		who(fieldGitCommits, "Agents commit", safety.AgentCommits, "Also merge, rebase, cherry-pick and revert. As usual follows the permission mode of the chat. Ask me asks in every mode."),
		who(fieldGitPushes, "Agents push", safety.AgentPushes, "Never blocks git push. Crude cannot see a push inside a script or a terminal."),
	)
}

// gitFetchField has the usual times and, when an agent or a file chose another
// one, that time.
func gitFetchField(minutes int) *ui.FieldState {
	times := gitFetchTimes
	options := make([]ui.FormOption, 0, len(times)+1)
	for _, time := range times {
		options = append(options, ui.FormOption{ID: strconv.Itoa(time.minutes), Label: time.label})
	}
	value := strconv.Itoa(minutes)
	if !slices.ContainsFunc(options, func(o ui.FormOption) bool { return o.ID == value }) {
		options = append(options, ui.FormOption{ID: value, Label: "Every " + value + " minutes"})
	}
	return ui.SelectFieldState(fieldGitFetch, "Look for new commits", value, options, "Crude fetches them from the server. Your files do not change until you pull.")
}

func (m *Model) lfsConfirmField(current setting.UI) *ui.FieldState {
	return m.applicationToggle(fieldLFSConfirm, "Ask before using Git LFS", !current.SkipLFSTrackConfirmation, "Git LFS keeps large files outside the normal history.")
}

// collectGit keeps the repositories of the workspace, which the Git panel
// owns, and an absent choice absent while it has its default.
func (m *Model) collectGit(cfg *setting.Git) {
	*cfg = m.layerBase.Git
	if minutes, err := strconv.Atoi(m.value(catGit, fieldGitFetch)); err == nil && minutes != cfg.FetchMinutesOrDefault() {
		cfg.FetchMinutes = &minutes
	}
	if pull := m.value(catGit, fieldGitPull); pull != cfg.PullOrDefault() {
		cfg.Pull = pull
	}
	if messages := m.value(catGit, fieldGitMessages); messages != cfg.CommitMessagesOrDefault() {
		cfg.CommitMessages = messages
	}
	cfg.MessageRules = m.value(catGit, fieldGitRules)
	if format := m.value(catGit, fieldGitFormat) == "on"; format != (cfg.FormatBeforeCommit != nil && *cfg.FormatBeforeCommit) {
		cfg.FormatBeforeCommit = &format
	}
	if signOff := m.value(catGit, fieldGitSignOff) == "on"; signOff != cfg.SignOffOrDefault() {
		cfg.SignOff = &signOff
	}
}

func (m *Model) collectAgentGit(cfg *setting.Safety) {
	cfg.AgentCommits, cfg.AgentPushes = m.layerBase.Safety.AgentCommits, m.layerBase.Safety.AgentPushes
	if commits := m.value(catGit, fieldGitCommits); commits != setting.AgentGitOrDefault(cfg.AgentCommits) {
		cfg.AgentCommits = commits
	}
	if pushes := m.value(catGit, fieldGitPushes); pushes != setting.AgentGitOrDefault(cfg.AgentPushes) {
		cfg.AgentPushes = pushes
	}
}
