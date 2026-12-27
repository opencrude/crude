package workspace

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"crude/workspace/gitrepo"

	"github.com/aymanbagabas/go-udiff"

	"crude/agent/prompt"
	"crude/agent/session"
	"crude/types/setting"
)

const (
	commitMessageDiffLimit = 48 << 10 // bytes of diff sent to the model
	commitMessageFileLimit = 12 << 10 // bytes of one file's diff
)

var ErrGitNoChanges = errors.New("there are no changes to describe")

// CommitMessageWriter drafts a commit message with the Errand model. It is
// prepared on the UI goroutine (the configuration is read there); Write only
// performs repository reads and the model request.
type CommitMessageWriter struct {
	Model     string
	completer session.TextCompleter
	git       *gitrepo.Service
	system    string
}

// ForRepository binds this writer's reads to the selected worktree.
func (writer CommitMessageWriter) ForRepository(service *gitrepo.Service) CommitMessageWriter {
	writer.git = service
	return writer
}

// PrepareCommitMessageWriter resolves the Errand model now and fails when no
// usable model is configured, so the UI can say why before starting.
func (w *Workspace) PrepareCommitMessageWriter() (CommitMessageWriter, error) {
	if w == nil || w.sessionCfg == nil {
		return CommitMessageWriter{}, errors.New("no model is configured for this workspace")
	}
	completer, err := w.sessionCfg.ErrandCompleter()
	if err != nil {
		return CommitMessageWriter{}, err
	}
	service := w.Git
	if service == nil {
		service = gitrepo.New(w.RootPath)
	}
	settings := w.EffectiveAppSettings().Git
	form := settings.CommitMessagesOrDefault()
	return CommitMessageWriter{Model: completer.Model, completer: completer, git: service, system: prompt.CommitMessageSystem(prompt.CommitMessageForm{
		Conventional: form == setting.GitMessagesConventional, SubjectOnly: form == setting.GitMessagesSubject, Rules: settings.MessageRules,
	})}, nil
}

// Write describes exactly what the commit would record: the staged set and the
// changes of the files in stage, which the commit stages first. emit streams
// the draft.
func (writer CommitMessageWriter) Write(ctx context.Context, stage []string, emit func(string)) (string, error) {
	if writer.git == nil {
		return "", errors.New("git service is unavailable")
	}
	snapshot, err := writer.git.Snapshot(ctx)
	if err != nil {
		return "", err
	}
	chosen := make(map[string]bool, len(stage))
	for _, path := range stage {
		chosen[path] = true
	}
	var toStage []gitrepo.Change
	for _, change := range snapshot.Changes {
		if change.Area != gitrepo.AreaStaged && chosen[change.Path] {
			toStage = append(toStage, change)
		}
	}
	staged := len(snapshot.StagedPaths()) != 0
	if !staged && len(toStage) == 0 {
		return "", ErrGitNoChanges
	}
	var comparisons []gitrepo.Comparison
	if len(toStage) != 0 {
		results, err := writer.git.CompareChanges(ctx, toStage)
		if err != nil {
			return "", err
		}
		for _, result := range results {
			if result.Err == nil {
				comparisons = append(comparisons, result.Comparison)
			}
		}
	}
	if staged {
		review, err := writer.git.ReviewCommit(ctx)
		if err != nil {
			return "", err
		}
		comparisons = append(comparisons, review.Comparisons...)
	}
	if len(comparisons) == 0 {
		return "", errors.New("the changes could not be loaded; refresh Git and review them before generating a message")
	}
	subjects := make([]string, 0, len(snapshot.RecentCommits))
	for _, commit := range snapshot.RecentCommits {
		subjects = append(subjects, commit.Subject)
	}
	request := prompt.CommitMessageRequest(snapshot.Branch, subjects, commitMessageDiff(comparisons))
	text, err := writer.completer.Complete(ctx, writer.system, request, emit)
	if err != nil {
		return "", err
	}
	message := CleanCommitMessage(text)
	if message == "" {
		return "", errors.New("the model returned an empty commit message")
	}
	return message, nil
}

// commitMessageDiff renders bounded unified diffs; binary and oversized files
// are named rather than dumped.
func commitMessageDiff(comparisons []gitrepo.Comparison) string {
	var out strings.Builder
	for _, comparison := range comparisons {
		if out.Len() >= commitMessageDiffLimit {
			fmt.Fprintf(&out, "… %d more files not shown\n", len(comparisons))
			break
		}
		path := comparison.Path
		switch {
		case comparison.Binary:
			fmt.Fprintf(&out, "Binary file %s changed\n", path)
			continue
		case !comparison.BeforePresent:
			fmt.Fprintf(&out, "New file %s\n", path)
		case !comparison.AfterPresent:
			fmt.Fprintf(&out, "Deleted file %s\n", path)
		}
		before, after, oldEncoding, newEncoding, err := comparison.TextVersions()
		if err != nil {
			fmt.Fprintf(&out, "Cannot decode %s: %v\n", path, err)
			continue
		}
		if oldEncoding != newEncoding {
			fmt.Fprintf(&out, "%s encoding changed from %s to %s\n", path, oldEncoding.Label(), newEncoding.Label())
		}
		diff := udiff.Unified("a/"+path, "b/"+path, before, after)
		if len(diff) > commitMessageFileLimit {
			diff = diff[:commitMessageFileLimit] + "\n… diff truncated\n"
		}
		out.WriteString(diff)
	}
	return out.String()
}

// CleanCommitMessage strips fences and quoting a model may add around the
// message and normalizes surrounding whitespace.
func CleanCommitMessage(text string) string {
	text = strings.TrimSpace(text)
	if after, ok := strings.CutPrefix(text, "```"); ok {
		text = after
		if newline := strings.IndexByte(text, '\n'); newline >= 0 && !strings.Contains(text[:newline], " ") {
			text = text[newline+1:]
		}
		text = strings.TrimSuffix(strings.TrimSpace(text), "```")
	}
	return strings.Trim(strings.TrimSpace(text), "\"`")
}
