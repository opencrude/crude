package gitrepo

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"time"

	"crude/internal/gitplatform"
)

// gitCheckoutBatch streams index blobs in working-tree form through one
// `git cat-file --batch --filters` process. Git applies the same eol
// conversion and smudge filters as `cat-file --filters --path=<path>`, so a
// review of many files starts one process instead of one per file. The batch
// belongs to one review state and one context; close ends the process.
type gitCheckoutBatch struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout *bufio.Reader
	stderr *gitBoundedOutput
	start  time.Time
	failed error
	// sentinel names an object that does not exist; see read.
	sentinel string
}

// checkoutText returns object in the working-tree form Git checks out at rel.
// Paths that the line protocol cannot carry, and a batch that failed, use the
// single-file command, which gives the same bytes.
func (state *gitReviewState) checkoutText(ctx context.Context, rel, object string) (string, error) {
	if strings.ContainsAny(rel, "\r\n") || strings.TrimSpace(rel) != rel {
		return gitCheckoutText(ctx, state.root, rel, object)
	}
	if state.checkout == nil {
		state.checkout = startGitCheckoutBatch(ctx, state.root)
	}
	if state.checkout.failed != nil {
		return gitCheckoutText(ctx, state.root, rel, object)
	}
	text, err := state.checkout.read(rel, object)
	if err != nil && ctx.Err() != nil {
		return "", ctx.Err()
	}
	if _, ok := errors.AsType[gitCheckoutProtocolError](err); ok {
		// The stream is no longer in step. Stop it and answer this file the
		// slow way; later files in this state use the slow way too.
		state.checkout.close()
		state.checkout.failed = err
		return gitCheckoutText(ctx, state.root, rel, object)
	}
	return text, err
}

type gitCheckoutProtocolError struct{ error }

func startGitCheckoutBatch(ctx context.Context, root string) *gitCheckoutBatch {
	var nonce [20]byte
	_, _ = rand.Read(nonce[:])
	batch := &gitCheckoutBatch{start: time.Now(), stderr: &gitBoundedOutput{limit: 1 << 20}, sentinel: hex.EncodeToString(nonce[:])}
	cmd := exec.CommandContext(ctx, "git", append(append(gitplatform.Args(), "-C", root), "cat-file", "--batch", "--filters")...)
	cmd.WaitDelay = time.Second
	cmd.Stderr = batch.stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		batch.failed = err
		return batch
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		batch.failed = err
		return batch
	}
	if err := cmd.Start(); err != nil {
		batch.failed = err
		return batch
	}
	batch.cmd, batch.stdin, batch.stdout = cmd, stdin, bufio.NewReaderSize(stdout, 64<<10)
	return batch
}

func (b *gitCheckoutBatch) read(rel, object string) (string, error) {
	// With --filters Git writes the converted bytes but reports the stored
	// size in the header, so the size cannot frame the content. Each request
	// is followed by a sentinel for an object that does not exist; its
	// "missing" line marks the end of the content. The sentinel is random per
	// process, so file content cannot imitate it.
	if _, err := io.WriteString(b.stdin, object+" "+rel+"\n"+b.sentinel+" "+rel+"\n"); err != nil {
		return "", gitCheckoutProtocolError{fmt.Errorf("git cat-file batch: %w", err)}
	}
	header, err := b.stdout.ReadString('\n')
	if err != nil {
		return "", gitCheckoutProtocolError{fmt.Errorf("git cat-file batch: %w", err)}
	}
	fields := strings.Fields(header)
	missing := b.sentinel + " missing\n"
	if len(fields) == 2 && (fields[1] == "missing" || fields[1] == "ambiguous") {
		if line, err := b.stdout.ReadString('\n'); err != nil || line != missing {
			return "", gitCheckoutProtocolError{errors.New("git cat-file batch: the stream lost its place")}
		}
		return "", fmt.Errorf("git cat-file: %s is %s", object, fields[1])
	}
	if len(fields) != 3 || fields[0] != object || fields[1] != "blob" {
		return "", gitCheckoutProtocolError{fmt.Errorf("git cat-file batch: unexpected header %q", strings.TrimSpace(header))}
	}
	end := "\n" + missing
	var content []byte
	overflow := false
	for {
		line, err := b.stdout.ReadSlice('\n')
		if err != nil && !errors.Is(err, bufio.ErrBufferFull) {
			return "", gitCheckoutProtocolError{fmt.Errorf("git cat-file batch: %w", err)}
		}
		if !overflow {
			content = append(content, line...)
			if int64(len(content)) > gitComparisonLimit+int64(len(end)) {
				// Keep reading to the sentinel so the stream stays in step,
				// but stop keeping bytes.
				overflow, content = true, append(content[:0], content[len(content)-len(end):]...)
			}
		} else {
			content = append(content, line...)
			content = content[max(0, len(content)-len(end)):]
		}
		if err == nil && bytes.HasSuffix(content, []byte(end)) {
			break
		}
	}
	if overflow {
		return "", errors.New("git comparison exceeds the 64 MiB review limit")
	}
	return string(content[:len(content)-len(end)]), nil
}

// close ends the process. A nil batch, or one that never started, is a no-op.
func (b *gitCheckoutBatch) close() {
	if b == nil || b.cmd == nil {
		return
	}
	_ = b.stdin.Close()
	_ = b.cmd.Wait()
	observeGit([]string{"cat-file"}, b.start)
	b.cmd = nil
}
