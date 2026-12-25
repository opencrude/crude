// Package planevidence formats immutable, bounded planning measurements.
// Session owns command admission, evidence identity and journal transactions.
package planevidence

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"crude/agent/worktree"
	"crude/types/command"
	"crude/types/conversation"
)

const (
	maxEvidenceOutputBytes  = 12 << 10
	maxEvidenceExcerptBytes = 24 << 10
	maxEvidenceArchiveRaw   = 8 << 20
	maxEvidenceArchiveBytes = 256 << 10
	// MaxRecordBytes bounds each serialized record read or written by the journal.
	MaxRecordBytes = 1 << 20
)

// Exact reports whether the complete file change is retained, not an excerpt only.
func (d Delta) Exact() bool { return d.exact }

// Outcome classifies settled process facts without consulting a session.
func Outcome(r command.Result) (conversation.PlanEvidenceStatus, string) {
	switch {
	case r.Cancelled || r.TimedOut || r.OutputDescriptor.Status == command.Killed:
		return conversation.PlanEvidenceInterrupted, "The command was stopped or timed out."
	case r.Uncertain || r.ExitCode == nil || *r.ExitCode < 0:
		return conversation.PlanEvidenceInconclusive, "No confirmed process exit code was recorded."
	case (r.OutputDescriptor.Status == command.Failed || r.OutputDescriptor.Status == command.Completed) && *r.ExitCode != 0:
		return conversation.PlanEvidenceFailed, "The command exited with a nonzero code."
	case r.OutputDescriptor.Status == command.Completed && *r.ExitCode == 0 && r.Error == "":
		return conversation.PlanEvidencePassed, "The command exited with code 0."
	default:
		return conversation.PlanEvidenceInconclusive, "The process result did not establish a pass or failure."
	}
}

// Delta is one bounded exact snapshot or readable excerpt.
type Delta struct {
	Digest, Note string
	data         string
	archive      []byte
	omitted      int
	exact        bool
}

// Snapshot formats a reviewed delta and keeps exact bytes when they fit the archive bound.
func Snapshot(delta worktree.PlanDelta) Delta {
	out := Delta{Digest: delta.Digest, exact: true}
	var b strings.Builder
	for _, change := range delta.Changes {
		if len(change.Path)+investigationFileSize(change.Before)+investigationFileSize(change.After) > maxEvidenceExcerptBytes-b.Len() {
			out.exact = false
			break
		}
		line := investigationChangeEvidence(change, false)
		if len(line) > maxEvidenceExcerptBytes-b.Len() {
			out.exact = false
			break
		}
		b.WriteString(line)
	}
	if !out.exact {
		// For larger normal source files, keep a readable excerpt around the
		// first change and the full, lossless snapshot within a separate bound.
		b.Reset()
		for i, change := range delta.Changes {
			if len(change.Path) > maxEvidenceExcerptBytes-b.Len() {
				out.omitted = len(delta.Changes) - i
				break
			}
			line := investigationChangeEvidence(change, true)
			if len(line) > maxEvidenceExcerptBytes-b.Len() {
				out.omitted = len(delta.Changes) - i
				break
			}
			b.WriteString(line)
		}
		out.archive = compressInvestigationDelta(delta.Changes)
		out.exact = len(out.archive) != 0
	}
	out.data = b.String()
	if len(delta.Changes) == 0 {
		out.Note = "The measured files match the accepted baseline."
	}
	return out
}

func investigationFileSize(file *worktree.File) int {
	if file == nil {
		return 0
	}
	return len(file.Data)
}

func investigationChangeEvidence(change worktree.Change, excerpt bool) string {
	offset := 0
	if excerpt && change.Before != nil && change.After != nil {
		a, b := change.Before.Data, change.After.Data
		for offset < min(len(a), len(b)) && a[offset] == b[offset] {
			offset++
		}
		offset = max(0, offset-80)
	}
	return fmt.Sprintf("    %q\n%s%s", change.Path,
		investigationFileEvidence("Baseline", change.Before, excerpt, offset),
		investigationFileEvidence("Checkout", change.After, excerpt, offset))
}

func investigationFileEvidence(label string, f *worktree.File, excerpt bool, offset int) string {
	if f == nil {
		return fmt.Sprintf("      %s: absent\n", label)
	}
	header := fmt.Sprintf("      %s: %q, mode %#o, SHA-256 %s\n", label, f.Type, f.Mode, f.Hash)
	if excerpt {
		end := min(len(f.Data), offset+256)
		return header + fmt.Sprintf("      Bytes %d–%d of %d: %q\n", offset, end, len(f.Data), f.Data[offset:end])
	}
	// Preserve exact bytes, including binary/invalid UTF-8, without
	// interpreting any as markup or terminal controls.
	return header + fmt.Sprintf("      Bytes: %q\n", f.Data)
}

type evidenceArchiveBuffer struct{ bytes.Buffer }

func (b *evidenceArchiveBuffer) Write(p []byte) (int, error) {
	if len(p) > maxEvidenceArchiveBytes-b.Len() {
		return 0, errors.New("compressed investigation delta exceeds the evidence limit")
	}
	return b.Buffer.Write(p)
}

func compressInvestigationDelta(changes []worktree.Change) []byte {
	total := 0
	for _, change := range changes {
		total += len(change.Path) + investigationFileSize(change.Before) + investigationFileSize(change.After) + 256
		if total > maxEvidenceArchiveRaw {
			return nil
		}
	}
	var b evidenceArchiveBuffer
	zip, _ := gzip.NewWriterLevel(&b, gzip.BestSpeed)
	writeErr := json.NewEncoder(zip).Encode(changes)
	if closeErr := zip.Close(); writeErr != nil || closeErr != nil {
		return nil
	}
	return b.Bytes()
}

// Record holds the immutable facts of one measured command.
type Record struct {
	ID         string
	Generation uint64
	Baseline   string
	BaseCommit string
	CWD, Args  string
	Source     string
	Started    time.Time
	Finished   *time.Time
	Status     conversation.PlanEvidenceStatus
	Note       string
	Before     Delta
	After      Delta
	Result     *command.Result
}

// Blob encodes the record and its content address.
func (r Record) Blob(label string) (conversation.PlanEvidenceRef, []byte) {
	var b strings.Builder
	fmt.Fprintf(&b, "# Investigation command\n\nResult: **%s**. %s\n", r.Status, r.Note)
	fmt.Fprintf(&b, "\n    Record: %s\n    Turn: %d\n    Started: %s\n", r.ID, r.Generation, r.Started.Format(time.RFC3339Nano))
	if r.Finished != nil {
		fmt.Fprintf(&b, "    Result recorded: %s\n", r.Finished.Format(time.RFC3339Nano))
	}
	fmt.Fprintf(&b, "    Accepted baseline SHA-256: %s\n    Git base: %q\n", r.Baseline, r.BaseCommit)
	fmt.Fprintf(&b, "    Working directory: %s\n    Argv: %s\n", r.CWD, r.Args)
	if r.Source != "" {
		fmt.Fprintf(&b, "    Command text: %s\n", r.Source)
	}
	b.WriteString("\nThe file review covers accepted project files and non-ignored changes. It does not include disposable ignored output. Quoted values show exact bytes with escapes.\n")
	writeEvidenceDelta(&b, "Before the command", r.Before)
	writeEvidenceDelta(&b, "After the command", r.After)
	if result := r.Result; result != nil {
		fmt.Fprintf(&b, "\n## Process result\n\n    Process status: %q\n", result.OutputDescriptor.Status)
		if result.ExitCode != nil {
			fmt.Fprintf(&b, "    Exit code: %d\n", *result.ExitCode)
		}
		fmt.Fprintf(&b, "    Cancelled: %t; timed out: %t; uncertain: %t\n", result.Cancelled, result.TimedOut, result.Uncertain)
		if result.Error != "" {
			fmt.Fprintf(&b, "    Process error (excerpt): %q\n", investigationBound(result.Error, 512))
		}
		fmt.Fprintf(&b, "\n## Output\n\n    Captured bytes: %d; omitted by the command owner: %d\n", result.OutputDescriptor.TotalBytes, result.OutputDescriptor.OmittedBytes)
		if result.OutputDescriptor.RetentionError != "" {
			fmt.Fprintf(&b, "    Output retention issue: %q\n", investigationBound(result.OutputDescriptor.RetentionError, 512))
		}
		if result.OutputEncoding != "" {
			fmt.Fprintf(&b, "    Encoding: %q\n", investigationBound(result.OutputEncoding, 32))
		}
		output := investigationBound(result.Output, maxEvidenceOutputBytes)
		if len(output) != len(result.Output) {
			fmt.Fprintf(&b, "    Evidence excerpt: first %d of %d presented bytes\n", len(output), len(result.Output))
		}
		fmt.Fprintf(&b, "    %q\n", output)
	}
	writeEvidenceArchive(&b, "Before", r.Before)
	writeEvidenceArchive(&b, "After", r.After)
	body := []byte(b.String())
	return conversation.PlanEvidenceRef{Digest: Digest(body), Command: label, Status: r.Status}, body
}

func writeEvidenceDelta(b *strings.Builder, heading string, delta Delta) {
	fmt.Fprintf(b, "\n## %s\n\n", heading)
	if delta.Digest == "" && delta.Note == "" {
		b.WriteString("No verified snapshot was recorded.\n")
		return
	}
	if delta.Note != "" {
		fmt.Fprintln(b, delta.Note+"\n")
	}
	if delta.Digest != "" {
		fmt.Fprintf(b, "    Reviewed delta SHA-256: %s\n", delta.Digest)
	}
	b.WriteString(delta.data)
	if delta.omitted != 0 {
		fmt.Fprintf(b, "\n%d changed files are not shown in the excerpt.\n", delta.omitted)
	}
	if !delta.exact && delta.data != "" {
		b.WriteString("\nThe full file changes exceeded the evidence limit and were not retained.\n")
	}
}

func writeEvidenceArchive(b *strings.Builder, name string, delta Delta) {
	if len(delta.archive) == 0 {
		return
	}
	fmt.Fprintf(b, "\n## %s: Exact file changes\n\nThe file excerpts appear above. This archive preserves the exact changed files. Decode base64, then decompress gzip to read the JSON. The file `data` values are base64.\n\nArchive SHA-256: `%s`\n\n```text\n", name, Digest(delta.archive))
	encoded := base64.StdEncoding.EncodeToString(delta.archive)
	for len(encoded) > 0 {
		n := min(len(encoded), 76)
		b.WriteString(encoded[:n])
		b.WriteByte('\n')
		encoded = encoded[n:]
	}
	b.WriteString("```\n")
}

func investigationBound(value string, size int) string { return value[:min(len(value), size)] }

// Label returns a bounded quoted label for the plan review.
func Label(command string) string {
	command = strings.Join(strings.Fields(investigationBound(command, 512)), " ")
	quoted := strconv.Quote(command)
	label := quoted[1 : len(quoted)-1]
	if len(label) > 120 {
		// QuoteToASCII is only needed for a clipped label: cut ASCII without
		// splitting a display rune, while the report still holds exact argv.
		quoted = strconv.QuoteToASCII(command)
		label = quoted[1:118] + "…"
	}
	return label
}

// Digest returns the canonical content address of a record.
func Digest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// ValidDigest reports whether a string is a canonical SHA-256 address.
func ValidDigest(digest string) bool {
	return len(digest) == sha256.Size*2 && strings.Trim(digest, "0123456789abcdef") == ""
}
