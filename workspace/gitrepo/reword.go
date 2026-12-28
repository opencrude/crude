package gitrepo

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
)

// rewordLimit is the most commits that one message edit rewrites. Each is one
// small object; a branch point further back is a job for Git in a terminal.
const rewordLimit = 2000

// previewReword checks a new message for any commit of the current branch. Git
// names a commit by its content, so the commit and every one built on it get a
// new ID. Their files stay the same: the action needs no clean working tree
// and never touches the index.
func (s *Service) previewReword(ctx context.Context, repo *git.Repository, root string, selection CommitSelection) (CommitActionPreview, error) {
	head, err := gitLogResolve(ctx, root, "HEAD")
	if err != nil || head != selection.Head {
		return CommitActionPreview{}, ErrCommitActionStale
	}
	chain, err := rewordChain(ctx, root, selection)
	if err != nil {
		return CommitActionPreview{}, err
	}
	message, err := readCommitMessage(ctx, root, selection.Commit)
	if err != nil {
		return CommitActionPreview{}, err
	}
	signed := 0
	for i, hash := range chain {
		raw, err := readRawCommit(repo, hash)
		if err != nil {
			return CommitActionPreview{}, err
		}
		header, _, _ := bytes.Cut(raw, []byte("\n\n"))
		if bytes.Contains(header, []byte("\ngpgsig")) {
			signed++
		}
		if i == 0 && bytes.Contains(header, []byte("\nencoding ")) {
			return CommitActionPreview{}, errors.New("this commit does not use UTF-8 text. Use Git in the terminal to edit its message")
		}
	}
	published, err := publishedOn(ctx, root, selection.Commit)
	if err != nil {
		return CommitActionPreview{}, err
	}
	return CommitActionPreview{RepositoryRoot: root, Token: gitCommitActionToken(root, selection, nil), Message: message,
		Rewrites: len(chain), Signed: signed, Published: published}, nil
}

// rewordChain lists the commit and then the commits built on it, parents
// before children, up to the head of the branch.
func rewordChain(ctx context.Context, root string, selection CommitSelection) ([]string, error) {
	chain := []string{selection.Commit}
	if selection.Commit == selection.Head {
		return chain, nil
	}
	out, err := gitStdout(ctx, root, nil, "--no-replace-objects", "rev-list", "--topo-order", "--reverse", "--ancestry-path", selection.Commit+".."+selection.Head, "--")
	if err != nil {
		return nil, err
	}
	later := strings.Fields(string(out))
	switch {
	case len(later) == 0:
		return nil, fmt.Errorf("this commit is not on %s. Switch to its branch first", selection.Branch)
	case len(later) >= rewordLimit:
		return nil, fmt.Errorf("%d commits follow this one. Use Git in the terminal to edit a message this far back", len(later))
	}
	return append(chain, later...), nil
}

// publishedOn names a remote branch that already has the commit, or nothing.
func publishedOn(ctx context.Context, root, commit string) (string, error) {
	out, err := gitStdout(ctx, root, nil, "for-each-ref", "--contains="+commit, "--format=%(refname:lstrip=2)", "refs/remotes/")
	if err != nil {
		return "", err
	}
	for name := range strings.FieldsSeq(string(out)) {
		if !strings.HasSuffix(name, "/HEAD") {
			return name, nil
		}
	}
	return "", nil
}

// reword writes the commits again with the new message in the first of them,
// then moves the branch in one step. Nothing changes when any part fails.
func (s *Service) reword(ctx context.Context, root string, selection CommitSelection, message string) error {
	repo, _, err := s.open()
	if err != nil {
		return err
	}
	defer closeGitRepository(repo)
	chain, err := rewordChain(ctx, root, selection)
	if err != nil {
		return err
	}
	renamed := make(map[string]string, len(chain))
	for i, hash := range chain {
		if err := ctx.Err(); err != nil {
			return err
		}
		raw, err := readRawCommit(repo, hash)
		if err != nil {
			return err
		}
		var body []byte
		if i == 0 {
			body = []byte(message + "\n")
		}
		if renamed[hash], err = writeRawCommit(repo, rewriteCommit(raw, renamed, body)); err != nil {
			return err
		}
	}
	_, err = gitStdout(ctx, root, nil, "update-ref", "--no-deref", "-m", "Crude: edit commit message", "refs/heads/"+selection.Branch, renamed[selection.Head], selection.Head)
	return err
}

// rewriteCommit returns a commit with its parents renamed and, unless body is
// nil, another message. Every other byte stays: the tree, the author, the
// dates. A signature covers the old bytes, so it is left out.
func rewriteCommit(raw []byte, renamed map[string]string, body []byte) []byte {
	header, message, _ := bytes.Cut(raw, []byte("\n\n"))
	if body == nil {
		body = message
	}
	var out bytes.Buffer
	signature := false
	for line := range bytes.SplitSeq(bytes.TrimRight(header, "\n"), []byte("\n")) {
		if signature && bytes.HasPrefix(line, []byte(" ")) {
			continue
		}
		if signature = bytes.HasPrefix(line, []byte("gpgsig")); signature {
			continue
		}
		if parent, ok := bytes.CutPrefix(line, []byte("parent ")); ok {
			if next := renamed[string(parent)]; next != "" {
				line = []byte("parent " + next)
			}
		}
		out.Write(line)
		out.WriteByte('\n')
	}
	out.WriteByte('\n')
	out.Write(body)
	return out.Bytes()
}

func readRawCommit(repo *git.Repository, hash string) ([]byte, error) {
	object, err := repo.Storer.EncodedObject(plumbing.CommitObject, plumbing.NewHash(hash))
	if err != nil {
		return nil, fmt.Errorf("could not read commit %.12s: %w", hash, err)
	}
	reader, err := object.Reader()
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	return io.ReadAll(reader)
}

func writeRawCommit(repo *git.Repository, raw []byte) (string, error) {
	object := repo.Storer.NewEncodedObject()
	object.SetType(plumbing.CommitObject)
	writer, err := object.Writer()
	if err != nil {
		return "", err
	}
	if _, err := writer.Write(raw); err != nil {
		return "", errors.Join(err, writer.Close())
	}
	if err := writer.Close(); err != nil {
		return "", err
	}
	hash, err := repo.Storer.SetEncodedObject(object)
	if err != nil {
		return "", fmt.Errorf("could not write the new commit: %w", err)
	}
	return hash.String(), nil
}
