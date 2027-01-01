package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"crude/agent/prompt"
	"crude/workspace/gitrepo"
)

// GitHelpRequest identifies immutable Git evidence. A conflict is bound to the
// exact file version being reviewed, not to the current editor or selection.
type GitHelpRequest struct{ Commit, Base, Conflict, Fingerprint string }

// GitHelpResult is a read-only explanation or a set of proposed choices.
type GitHelpResult struct {
	Text    string
	Choices []gitrepo.ConflictChoice
}

// ReviewGit asks Errand about just the named evidence. No model output is
// executable and this request never modifies files, the index or a draft.
func (writer CommitMessageWriter) ReviewGit(ctx context.Context, in GitHelpRequest) (GitHelpResult, error) {
	var out GitHelpResult
	if writer.git == nil {
		return out, errors.New("select a repository first")
	}
	if in.Conflict != "" && (in.Commit != "" || in.Base != "") || in.Conflict == "" && (in.Commit == "" || in.Fingerprint != "") {
		return out, gitrepo.ErrReviewStale
	}
	if in.Conflict != "" {
		file, err := writer.git.ConflictFile(ctx, in.Conflict)
		if err != nil {
			return out, err
		}
		if in.Fingerprint == "" || file.Fingerprint != in.Fingerprint {
			return out, gitrepo.ErrReviewStale
		}
		regions := file.Conflicts()
		if len(regions) == 0 {
			return out, errors.New("no conflicts remain in this file")
		}
		data, err := json.Marshal(regions)
		if err != nil {
			return out, err
		}
		if len(data) > commitMessageDiffLimit {
			return out, errors.New("the conflicts are too large for a suggestion. Choose the changes in the viewer")
		}
		system, user := prompt.GitConflictSuggestion(file.Path, string(data))
		text, err := writer.completer.Complete(ctx, system, user, nil)
		if err != nil {
			return out, err
		}
		if err := ctx.Err(); err != nil {
			return out, err
		}
		current, err := writer.git.ConflictFile(ctx, in.Conflict)
		if err != nil {
			return out, err
		}
		if current.Fingerprint != in.Fingerprint {
			return out, gitrepo.ErrReviewStale
		}
		out.Choices, err = gitSuggestedChoices(text, len(regions))
		return out, err
	}
	var view gitrepo.CommitOverview
	var err error
	if in.Base != "" {
		view, err = writer.git.RangeOverview(ctx, in.Base, in.Commit)
	} else {
		view, err = writer.git.CommitOverview(ctx, in.Commit)
	}
	if err != nil {
		return out, err
	}
	if view.Commit.Hash != in.Commit || in.Commit == "" {
		return out, gitrepo.ErrReviewStale
	}
	// Root entries are additions. CompareRevisionFile skips the old tree
	// for A and requires a complete revision ID even for that unused side.
	base := in.Commit
	if len(view.Parents) > 0 {
		base = view.Parents[0]
	}
	var diff strings.Builder
	// Reserve room for an accurate omission notice, including entries not
	// returned in the bounded overview. Never cut a path or a UTF-8 character.
	shown := 0
	for _, file := range view.Files {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		if shown == 32 {
			break
		}
		var part string
		if file.Binary {
			part = fmt.Sprintf("Binary file: %s\n", file.Path)
		} else {
			comparison, err := writer.git.CompareRevisionFile(ctx, gitrepo.RevisionFile{Base: base, Target: in.Commit, Change: file.Change()})
			if err != nil {
				return out, err
			}
			if comparison.MetadataOnly || len(comparison.Before)+len(comparison.After) > 1<<20 {
				part = fmt.Sprintf("Large file omitted: %s\n", file.Path)
			} else {
				part = commitMessageDiff([]gitrepo.Comparison{comparison})
			}
		}
		if diff.Len()+len(part) > commitMessageDiffLimit-64 {
			break
		}
		diff.WriteString(part)
		shown++
	}
	if omitted := len(view.Files) + view.Hidden - shown; omitted > 0 {
		fmt.Fprintf(&diff, "\nFiles omitted: %d\n", omitted)
	}
	title := gitHelpTitle(in, view.Commit.Subject)
	system, user := prompt.GitExplanation(title, diff.String())
	text, err := writer.completer.Complete(ctx, system, user, nil)
	if err != nil {
		return out, err
	}
	if err := ctx.Err(); err != nil {
		return out, err
	}
	out.Text = strings.TrimSpace(text)
	if len(out.Text) > 128<<10 {
		return GitHelpResult{}, errors.New("the explanation is too long. Select a smaller change")
	}
	if out.Text == "" {
		return out, errors.New("the model returned no explanation")
	}
	return out, nil
}

func gitHelpTitle(in GitHelpRequest, subject string) string {
	if in.Base != "" {
		return in.Base + ".." + in.Commit
	}
	return in.Commit + " " + subject
}

func gitSuggestedChoices(text string, count int) ([]gitrepo.ConflictChoice, error) {
	invalid := errors.New("the model did not return one choice for each conflict. Review the file manually")
	var choices []gitrepo.ConflictChoice
	if err := json.Unmarshal([]byte(text), &choices); err != nil || len(choices) != count {
		return nil, invalid
	}
	for i, c := range choices {
		switch c {
		case gitrepo.ChooseCurrent, gitrepo.ChooseIncoming, gitrepo.ChooseBoth:
		case "undecided":
			choices[i] = gitrepo.ChooseNone
		default:
			return nil, invalid
		}
	}
	return choices, nil
}
