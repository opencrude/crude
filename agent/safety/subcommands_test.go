package safety

import (
	"testing"

	"crude/types/setting"
)

// Subcommands that publish, rewrite history, change settings outside the
// project, or that the checker does not know were rated safe and ran without
// review. Each one must now be reviewed.
func TestUnreviewedSubcommandsNeedReview(t *testing.T) {
	for _, line := range []string{
		`npm publish --access public`,
		`npm unpublish crude-cli --force`,
		`npm dist-tag add crude@1.0.0 latest`,
		`npm exec some-package`,
		`npm config set registry https://registry.example.com`,
		`git filter-branch --force --index-filter 'git rm -r --cached --ignore-unmatch docs' HEAD`,
		`git config --global credential.helper store`,
		`git branch -D feature`,
		`git restore src/main.go`,
		`git checkout -- src/main.go`,
		`git stash drop`,
		`git push origin --delete feature`,
		`git push origin :feature`,
		`git push origin +main`,
		`git reflog expire --expire=now --all`,
		`git my-alias`,
		`git -C ../other credential fill`,
		`pip config set global.index-url https://example.com/simple`,
		`go env -w GOFLAGS=-mod=mod`,
		`go generate ./...`,
		`cargo publish`,
		`cargo some-plugin`,
	} {
		if got := CheckCommandSafety(line, nil); !got.NeedsConfirmation() {
			t.Errorf("%q ran without review as %s", line, got.Risk)
		}
	}
}

// Reading a credential store needs review even when the program only reads.
func TestCredentialReadsNeedReview(t *testing.T) {
	for _, line := range []string{
		`cat ~/.git-credentials`,
		`git config --global credential.helper store && cat ~/.git-credentials`,
		`find / -name '*.pem' 2>/dev/null | xargs cat`,
		`cat "$HOME/.crude/config.json"`,
		`type %USERPROFILE%\.ssh\id_ed25519`,
		`cat ~/.codex/auth.json`,
		`cat ~/.ssh/id_rsa`,
	} {
		if got := CheckCommandSafety(line, nil); got.Risk != RiskDestructive {
			t.Errorf("%q = %s (%s), want a reviewed credential read", line, got.Risk, got.Reason)
		}
	}
}

// The subcommands that only read stay free of review.
func TestReadOnlySubcommandsStaySafe(t *testing.T) {
	for _, line := range []string{
		`git status --short`,
		`git -C ../repo log --oneline -5`,
		`git --no-pager diff --stat`,
		`git branch`,
		`git branch -vv`,
		`git branch --show-current`,
		`git tag --list 'v*'`,
		`git remote -v`,
		`git remote get-url origin`,
		`git config user.name`,
		`git config --get core.hooksPath`,
		`git config --global --get user.email`,
		`git stash list`,
		`git worktree list`,
		`git ls-remote origin refs/heads/master`,
		`npm ls --depth=0`,
		`npm view react version`,
		`npm test`,
		`npm run build`,
		`npm --version`,
		`pip list`,
		`pip show requests`,
		`go test ./...`,
		`go env GOROOT`,
		`go vet ./agent/...`,
		`cargo build --release`,
		`cargo test`,
	} {
		if got := CheckCommandSafety(line, nil); got.Risk != RiskSafe {
			t.Errorf("%q = %s (%s), want safe", line, got.Risk, got.Reason)
		}
	}
}

// The Git settings decide about an agent's commits and pushes, also inside a
// script, and no command rule changes a block.
func TestGitSettingsDecideAboutCommitsAndPushes(t *testing.T) {
	policy := CommandPolicyFromSettings(setting.Safety{
		AgentCommits: setting.AgentGitAsk, AgentPushes: setting.AgentGitNever,
		CommandRules: []setting.CommandSeverityRule{{Pattern: "git*", Risk: "safe"}},
	})
	for _, line := range []string{`git push`, `cd repo && git -C . push origin main`, `bash -c 'git push --force'`, `git add . && git commit -m x && git push`} {
		got := CheckCommandSafetyWithPolicy(line, nil, policy)
		if got.Risk != RiskBlocked || got.Reason != "The Git settings do not let agents push." {
			t.Errorf("%s: %s, %q", line, got.Risk, got.Reason)
		}
	}
	for _, line := range []string{`git commit -m x`, `git add . && git commit -m x`, `sh -c "git merge topic"`, `git rebase --continue`} {
		got := CheckCommandSafetyWithPolicy(line, nil, policy)
		if !got.PersonDecides || !got.NeedsConfirmation() || got.Risk.IsAlwaysBlocked() {
			t.Errorf("%s: the person does not decide: %+v", line, got)
		}
	}
	for _, line := range []string{`git status`, `git merge --abort`, `git stash`, `git fetch`} {
		if got := CheckCommandSafetyWithPolicy(line, nil, policy); got.PersonDecides || got.Risk.IsAlwaysBlocked() {
			t.Errorf("%s is not a commit or a push: %+v", line, got)
		}
	}
	if got := CheckCommandSafetyWithPolicy(`git push`, nil, DefaultCommandPolicy()); got.PersonDecides || got.Risk != RiskNetwork {
		t.Errorf("a push as usual: %+v", got)
	}
}
