package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"crude/agent/planevidence"
	"crude/agent/prompt"
	"crude/agent/sessiondb"
	"crude/agent/worktree"
	"crude/types/command"
	"crude/types/conversation"
	"crude/workspace/fileio"
)

const (
	investigationJournalKey = "plan_evidence_journal"
	investigationBlobPrefix = "plan_evidence:"
	maxEvidenceCommands     = 24
	maxEvidenceArgsBytes    = 24 << 10

	errPlanEvidenceUnavailable = PlanReviewError("This investigation record is not available. Open the plan again.")
	errPlanEvidenceChanged     = PlanReviewError("Could not verify the investigation record. The file may have changed.")
)

// The journal is the session's bounded queue of evidence for its current
// planning cycle. The before image gets a content address before process start.
// Settlement publishes a new blob rather than changing any previously read
// bytes. Proposals bind their own immutable list of addresses.
type investigationEvidenceJournal struct {
	SessionID string                       `json:"session_id"`
	Cycle     string                       `json:"cycle"`
	Entries   []investigationEvidenceEntry `json:"entries"`
	Omitted   int                          `json:"omitted,omitempty"`
}

type investigationEvidenceEntry struct {
	CheckoutID string                       `json:"checkout_id"`
	Generation uint64                       `json:"generation"`
	Ref        conversation.PlanEvidenceRef `json:"ref"`
}

func (s *Session) loadInvestigationEvidenceJournal(ctx context.Context) (investigationEvidenceJournal, error) {
	var journal investigationEvidenceJournal
	raw, err := sessiondb.LoadRuntimeState(ctx, s.db, investigationJournalKey)
	if err != nil || len(raw) == 0 {
		return journal, err
	}
	err = strictControlJSON(raw, &journal)
	if err == nil && len(journal.Entries) > maxEvidenceCommands {
		err = errors.New("invalid investigation evidence journal length")
	}
	return journal, err
}

// beginInvestigationEvidence is called by the command owner with the actual
// process arguments and directory, while it holds the investigation tool
// lease. The owner invokes the returned function with the process facts, even
// when launch fails or the run stops. A missing completion cannot read as pass.
func (s *Session) beginInvestigationEvidence(ctx context.Context, generation uint64, checkout worktree.Context, cwd string, argv []string, sourceCommand ...string) (func(command.Result) error, error) {
	cycle := planInvestigationCycleFromContext(ctx)
	if generation == 0 || checkout.ID == "" || checkout.Investigation == nil ||
		checkout.Investigation.SessionID != s.sessionID || cycle == "" || checkout.Investigation.Cycle != cycle || s.db == nil {
		return nil, errPlanEvidenceUnavailable
	}
	// Quote exact byte sequences instead of letting a script insert Markdown
	// or terminal controls in the report. Bound these before launching.
	if len(argv) == 0 || len(argv) > maxEvidenceArgsBytes || len(cwd) > maxEvidenceArgsBytes {
		return nil, errors.New("investigation command arguments exceed the evidence limit")
	}
	args := make([]string, 0, len(argv))
	total := len(strconv.Quote(cwd))
	var source string
	if len(sourceCommand) != 0 {
		if len(sourceCommand[0]) > maxEvidenceArgsBytes {
			return nil, errors.New("investigation command text exceeds the evidence limit")
		}
		source = strconv.Quote(sourceCommand[0])
		total += len(source)
	}
	for _, arg := range argv {
		if len(arg) > maxEvidenceArgsBytes {
			return nil, errors.New("investigation command arguments exceed the evidence limit")
		}
		quoted := strconv.Quote(arg)
		total += len(quoted) + 1
		if total > maxEvidenceArgsBytes {
			return nil, errors.New("investigation command arguments exceed the evidence limit")
		}
		args = append(args, quoted)
	}
	service, err := s.executionService()
	if err != nil {
		return nil, err
	}
	before, err := service.Review(ctx, checkout.ID)
	if err != nil {
		return nil, fmt.Errorf("could not verify investigation files before launch: %w", err)
	}
	if before.ContextID != checkout.ID || !planevidence.ValidDigest(before.BaselineDigest) || before.BaselineDigest != checkout.BaselineDigest || !planevidence.ValidDigest(before.Digest) {
		return nil, errors.New("investigation baseline identity could not be verified")
	}
	delta := planevidence.Snapshot(before)
	record := planevidence.Record{
		ID: newMessageID(), Generation: generation,
		Baseline: before.BaselineDigest, BaseCommit: checkout.BaseCommit,
		CWD: strconv.Quote(cwd), Args: strings.Join(args, " "), Source: source, Before: delta,
		Started: time.Now().UTC(), Status: conversation.PlanEvidenceInconclusive,
		Note: "No terminal process result was recorded.",
	}
	label := planevidence.Label(strings.Join(argv, " "))
	if source != "" {
		label = planevidence.Label(sourceCommand[0])
	}
	s.planReviewMu.Lock()
	pending, err := s.stageInvestigationEvidence(ctx, checkout, record, label)
	s.planReviewMu.Unlock()
	if err != nil {
		return nil, err
	}
	var once sync.Once
	var finishErr error
	return func(result command.Result) error {
		once.Do(func() {
			finishErr = s.finishInvestigationEvidence(service, checkout.ID, pending, record, label, result)
		})
		return finishErr
	}, nil
}

// The lifetime owner may retain an active turn's exact binding after the user
// changes Plan mode for future turns. Locate the exact checkout, not the
// settings projection for the next turn.
func (s *Session) stageInvestigationEvidence(ctx context.Context, checkout worktree.Context, record planevidence.Record, label string) (conversation.PlanEvidenceRef, error) {
	bindings, err := readPlanInvestigations(ctx, s.db)
	if err != nil {
		return conversation.PlanEvidenceRef{}, err
	}
	i := slices.IndexFunc(bindings, func(b planInvestigationBinding) bool {
		return b.ID == checkout.ID && b.SourceID == checkout.SourceContextID && b.Cycle == checkout.Investigation.Cycle
	})
	if i < 0 {
		return conversation.PlanEvidenceRef{}, errPlanEvidenceUnavailable
	}
	cycle := bindings[i].Cycle
	journal, err := s.loadInvestigationEvidenceJournal(ctx)
	if err != nil {
		return conversation.PlanEvidenceRef{}, err
	}
	var retired []string
	if journal.SessionID != s.sessionID || journal.Cycle != cycle {
		for _, entry := range journal.Entries {
			retired = append(retired, entry.Ref.Digest)
		}
		journal = investigationEvidenceJournal{SessionID: s.sessionID, Cycle: cycle}
	}
	if len(journal.Entries) == maxEvidenceCommands {
		retired = append(retired, journal.Entries[0].Ref.Digest)
		journal.Entries = journal.Entries[1:]
		journal.Omitted++
	}
	ref, blob := record.Blob(label)
	journal.Entries = append(journal.Entries, investigationEvidenceEntry{CheckoutID: checkout.ID, Generation: record.Generation, Ref: ref})
	return ref, s.saveInvestigationEvidence(ctx, journal, ref, blob, retired)
}

func (s *Session) finishInvestigationEvidence(service ExecutionService, checkoutID string, pending conversation.PlanEvidenceRef, record planevidence.Record, label string, result command.Result) error {
	now := time.Now().UTC()
	record.Finished = &now
	record.Status, record.Note = planevidence.Outcome(result)
	record.Result = &result
	if result.OutputDescriptor.Status != command.Running && !result.Uncertain {
		// The tool context may have been cancelled; query the captured checkout
		// independently, but never wait without a deadline for postflight work.
		ctx, stop := context.WithTimeout(context.Background(), 10*time.Second)
		after, err := service.Review(ctx, checkoutID)
		stop()
		if err != nil || after.ContextID != checkoutID || after.BaselineDigest != record.Baseline || !planevidence.ValidDigest(after.Digest) {
			record.After.Note = "Could not verify files after the command."
			if evidenceExitDetermined(record.Status) {
				record.Status = conversation.PlanEvidenceInconclusive
				record.Note = record.After.Note
			}
		} else if after.Digest == record.Before.Digest {
			record.After.Digest = after.Digest
			record.After.Note = "The measured files match the before snapshot."
			if !record.Before.Exact() && evidenceExitDetermined(record.Status) {
				record.Status = conversation.PlanEvidenceInconclusive
				record.Note = "The file changes exceed the evidence limit. The exact inputs were not saved."
			}
		} else {
			record.After = planevidence.Snapshot(after)
			if evidenceExitDetermined(record.Status) {
				record.Status = conversation.PlanEvidenceInconclusive
				record.Note = "The measured files changed during the command."
			}
		}
	}
	s.planReviewMu.Lock()
	defer s.planReviewMu.Unlock()
	ctx := context.Background()
	journal, err := s.loadInvestigationEvidenceJournal(ctx)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(journal.Entries, func(c investigationEvidenceEntry) bool {
		return c.CheckoutID == checkoutID && c.Ref.Digest == pending.Digest
	})
	if journal.SessionID != s.sessionID || i < 0 {
		return errPlanEvidenceUnavailable
	}
	ref, blob := record.Blob(label)
	if record.Source == "" && result.Command != "" {
		ref.Command = planevidence.Label(result.Command)
	}
	journal.Entries[i].Ref = ref
	if err := s.saveInvestigationEvidence(ctx, journal, ref, blob, []string{pending.Digest}); err != nil {
		return err
	}
	if (result.OutputDescriptor.Status == command.Completed || result.OutputDescriptor.Status == command.Failed) && record.Status == conversation.PlanEvidenceInconclusive {
		return PlanReviewError("This command did not establish a result for the measured files. " + record.Note)
	}
	return nil
}

func evidenceExitDetermined(status conversation.PlanEvidenceStatus) bool {
	return status == conversation.PlanEvidencePassed || status == conversation.PlanEvidenceFailed
}

func (s *Session) saveInvestigationEvidence(ctx context.Context, journal investigationEvidenceJournal, ref conversation.PlanEvidenceRef, blob []byte, retire []string) error {
	if len(blob) > planevidence.MaxRecordBytes {
		return errors.New("investigation record exceeds the evidence limit")
	}
	raw, err := json.Marshal(journal)
	if err != nil {
		return err
	}
	updates := []sessiondb.RuntimeStateUpdate{
		{Key: investigationJournalKey, Value: raw},
		{Key: investigationBlobPrefix + ref.Digest, Value: blob},
	}
	return sessiondb.CommitRuntimeState(ctx, s.db, updates, evidenceRetiredKeys(s.planReview.Load(), journal, retire)...)
}

func evidenceRetiredKeys(review *planReviewRecord, journal investigationEvidenceJournal, candidates []string) []string {
	if len(candidates) == 0 {
		return nil
	}
	keep := make(map[string]bool)
	if review != nil {
		for _, revision := range review.Revisions {
			for _, ref := range revision.Evidence {
				keep[ref.Digest] = true
			}
		}
	}
	for _, entry := range journal.Entries {
		keep[entry.Ref.Digest] = true
	}
	var keys []string
	for _, digest := range candidates {
		if !keep[digest] && planevidence.ValidDigest(digest) {
			keys = append(keys, investigationBlobPrefix+digest)
			keep[digest] = true
		}
	}
	return keys
}

// proposedPlanEvidence binds only the planning cycle and input source of this
// completed turn. A fork keeps its saved revisions, not the source's journal.
func (s *Session) proposedPlanEvidence(ctx context.Context, journal investigationEvidenceJournal, generation uint64, cycle, sourceID string) ([]conversation.PlanEvidenceRef, int, error) {
	if cycle == "" || journal.Cycle != cycle || journal.SessionID != s.sessionID {
		return nil, 0, nil
	}
	bindings, err := readPlanInvestigations(ctx, s.db)
	if err != nil {
		return nil, 0, err
	}
	i := slices.IndexFunc(bindings, func(b planInvestigationBinding) bool { return b.Cycle == cycle && b.SourceID == sourceID })
	if i < 0 {
		return nil, 0, nil
	}
	var refs []conversation.PlanEvidenceRef
	for _, entry := range journal.Entries {
		if entry.CheckoutID == bindings[i].ID && entry.Generation <= generation {
			if _, err := s.loadPlanEvidence(ctx, entry.Ref.Digest); err != nil {
				return nil, 0, err
			}
			refs = append(refs, entry.Ref)
		}
	}
	return refs, journal.Omitted, nil
}

func (s *Session) loadPlanEvidence(ctx context.Context, digest string) ([]byte, error) {
	if !planevidence.ValidDigest(digest) {
		return nil, errPlanEvidenceUnavailable
	}
	raw, err := sessiondb.LoadRuntimeState(ctx, s.db, investigationBlobPrefix+digest)
	if err != nil || len(raw) == 0 {
		return nil, errPlanEvidenceUnavailable
	}
	if len(raw) > planevidence.MaxRecordBytes || planevidence.Digest(raw) != digest {
		return nil, errPlanEvidenceChanged
	}
	return raw, nil
}

func (s *Session) planEvidenceRevision(number int, digest string) (*planReviewRecord, error) {
	record, i := s.findPlanRevision(number)
	if i < 0 || !slices.ContainsFunc(record.Revisions[i].Evidence, func(ref conversation.PlanEvidenceRef) bool { return ref.Digest == digest }) {
		return nil, errPlanEvidenceUnavailable
	}
	return record, nil
}

// ReadPlanEvidence provides verified immutable Markdown to a read-only viewer.
// It never reads an editable plan file or resolves a caller-supplied path.
func (s *Session) ReadPlanEvidence(revision int, digest string) (string, error) {
	finish, err := s.beginPlanReviewOperation()
	if err != nil {
		return "", err
	}
	defer finish()
	if _, err := s.planEvidenceRevision(revision, digest); err != nil {
		return "", err
	}
	data, err := s.loadPlanEvidence(context.Background(), digest)
	return string(data), err
}

// OpenPlanEvidence verifies and materializes one revision's immutable record.
// The result is separate from the plan file and never opens an editable buffer.
func (s *Session) OpenPlanEvidence(revision int, digest string) (string, error) {
	finish, err := s.beginPlanReviewOperation()
	if err != nil {
		return "", err
	}
	defer finish()
	record, err := s.planEvidenceRevision(revision, digest)
	if err != nil {
		return "", err
	}
	return s.materializePlanEvidence(context.Background(), record.dir, digest)
}

func (s *Session) materializePlanEvidence(ctx context.Context, sessionDir, digest string) (string, error) {
	data, err := s.loadPlanEvidence(ctx, digest)
	if err != nil {
		return "", err
	}
	dir := filepath.Join(sessionDir, "plan-evidence")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", errPlanEvidenceUnavailable
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() {
		return "", errPlanEvidenceUnavailable
	}
	path := filepath.Join(dir, digest+".md")
	info, err = os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		if err := fileio.WriteAtomicNewChecked(path, data, 0400, nil); err != nil && !fileio.WriteCommitted(err) {
			return "", errPlanEvidenceUnavailable
		}
		info, err = os.Lstat(path)
	}
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0222 != 0 {
		return "", errPlanEvidenceChanged
	}
	existing, err := fileio.ReadRegularNoFollow(ctx, path, planevidence.MaxRecordBytes)
	if err != nil || planevidence.Digest(existing) != digest {
		return "", errPlanEvidenceChanged
	}
	return path, nil
}

func (s *Session) implementationEvidence(ctx context.Context, dir string, revision *planRevisionRecord, text string) (string, error) {
	refs := make([]prompt.PlanImplementationEvidenceRef, 0, len(revision.Evidence))
	for _, ref := range revision.Evidence {
		path, err := s.materializePlanEvidence(ctx, dir, ref.Digest)
		if err != nil {
			return "", err
		}
		refs = append(refs, prompt.PlanImplementationEvidenceRef{Path: path, Digest: ref.Digest, Status: string(ref.Status)})
	}
	return prompt.PlanImplementationEvidence(text, revision.Number, refs), nil
}
