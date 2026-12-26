package langserver

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestReviewedWatchRetainsOnlyExactTargetEvents(t *testing.T) {
	var registry reviewedWatchRegistry
	a, b := filepath.Join(t.TempDir(), "a"), filepath.Join(t.TempDir(), "b")
	tx, err := registry.begin([]string{a, b})
	if err != nil {
		t.Fatal(err)
	}
	if registry.deferEvent(t.Context(), a+"-unrelated", 2, nil) {
		t.Fatal("unrelated project input was deferred")
	}
	if err := tx.Check(); err == nil {
		t.Fatal("unrelated input did not revoke the review")
	}
	drainReviewedWatch(&registry, tx)
	tx, err = registry.begin([]string{a, b})
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.BeginCommit(a); err != nil {
		t.Fatal(err)
	}
	if !registry.deferEvent(t.Context(), a, 1, nil) {
		t.Fatal("atomic replacement event was not retained")
	}
	tx.EndCommit(a, true)
	if err := tx.BeginCommit(b); err != nil {
		t.Fatal(err)
	}
	tx.EndCommit(b, true)
	events := drainReviewedWatch(&registry, tx)
	if len(events) != 1 || events[0].path != a || events[0].kind != 1 {
		t.Fatalf("retained events = %+v", events)
	}
	if registry.deferEvent(t.Context(), a, 1, nil) {
		t.Fatal("completed transaction retained a later event")
	}
}

func TestReviewedWatchRefusesAmbiguousTargetChanges(t *testing.T) {
	for _, when := range []string{"before commit", "remove before commit", "unexpected write", "second create", "second remove", "remove after create", "watch gap"} {
		t.Run(when, func(t *testing.T) {
			var registry reviewedWatchRegistry
			a, b := filepath.Join(t.TempDir(), "a"), filepath.Join(t.TempDir(), "b")
			tx, err := registry.begin([]string{a, b})
			if err != nil {
				t.Fatal(err)
			}
			if when != "before commit" && when != "remove before commit" {
				if err := tx.BeginCommit(a); err != nil {
					t.Fatal(err)
				}
				tx.EndCommit(a, true)
			}
			switch when {
			case "before commit":
				registry.deferEvent(t.Context(), a, 2, nil)
			case "remove before commit":
				registry.deferEvent(t.Context(), a, 3, nil)
			case "unexpected write":
				registry.deferEvent(t.Context(), a, 2, nil)
			case "second create":
				registry.deferEvent(t.Context(), a, 1, nil)
				registry.deferEvent(t.Context(), a, 1, nil)
			case "second remove":
				registry.deferEvent(t.Context(), a, 3, nil)
				registry.deferEvent(t.Context(), a, 3, nil)
			case "remove after create":
				registry.deferEvent(t.Context(), a, 1, nil)
				registry.deferEvent(t.Context(), a, 3, nil)
			case "watch gap":
				registry.setReliable(false)
			}
			if err := tx.BeginCommit(b); err == nil {
				t.Fatal("ambiguous observation admitted another commit")
			}
			drainReviewedWatch(&registry, tx)
		})
	}
}

func TestReviewedWatchKeepsFirstReasonForRefusal(t *testing.T) {
	var registry reviewedWatchRegistry
	path := filepath.Join(t.TempDir(), "notes.txt")
	tx, err := registry.begin([]string{path})
	if err != nil {
		t.Fatal(err)
	}
	registry.deferEvent(t.Context(), path, 1, nil)
	registry.setReliable(false)
	err = tx.BeginCommit(path)
	if err == nil || !strings.Contains(err.Error(), `a file creation for "notes.txt" before the reviewed write`) {
		t.Fatalf("the refusal lost the original file event: %v", err)
	}
	if final := tx.Check(); final == nil || final.Error() != err.Error() || strings.Contains(final.Error(), filepath.Dir(path)) {
		t.Fatalf("the final check lost the first reason or exposed a directory: %v", final)
	}
}

func TestReviewedWatchRetainsAtomicRemoveCreateSequence(t *testing.T) {
	for _, beforeReturn := range []bool{true, false} {
		t.Run(map[bool]string{true: "during commit", false: "after commit"}[beforeReturn], func(t *testing.T) {
			var registry reviewedWatchRegistry
			a, b := filepath.Join(t.TempDir(), "a"), filepath.Join(t.TempDir(), "b")
			tx, err := registry.begin([]string{a, b})
			if err != nil {
				t.Fatal(err)
			}
			if err := tx.BeginCommit(a); err != nil {
				t.Fatal(err)
			}
			if !beforeReturn {
				tx.EndCommit(a, true)
			}
			for _, kind := range []int{3, 1} {
				if !registry.deferEvent(t.Context(), a, kind, func() {
					t.Fatal("own atomic replacement invalidated its semantic source")
				}) {
					t.Fatal("own atomic replacement event was not retained")
				}
			}
			if beforeReturn {
				tx.EndCommit(a, true)
			}
			if err := tx.BeginCommit(b); err != nil {
				t.Fatal("own atomic replacement stopped the next reviewed file", err)
			}
			tx.EndCommit(b, true)
			if err := tx.Check(); err != nil {
				t.Fatal(err)
			}
			events := drainReviewedWatch(&registry, tx)
			if len(events) != 2 || events[0].path != a || events[0].kind != 3 ||
				events[1].path != a || events[1].kind != 1 {
				t.Fatalf("native replacement evidence was lost or reordered: %+v", events)
			}
		})
	}
}

func TestReviewedWatchCannotStartDuringGap(t *testing.T) {
	var registry reviewedWatchRegistry
	registry.setReliable(false)
	if _, err := registry.begin([]string{filepath.Join(t.TempDir(), "file")}); err == nil {
		t.Fatal("review started while project observation was incomplete")
	}
	registry.setReliable(true)
	tx, err := registry.begin([]string{filepath.Join(t.TempDir(), "file")})
	if err != nil {
		t.Fatal(err)
	}
	drainReviewedWatch(&registry, tx)
}

func TestReviewedWatchOverflowDoesNotDropEvent(t *testing.T) {
	var registry reviewedWatchRegistry
	path := filepath.Join(t.TempDir(), "file")
	tx, err := registry.begin([]string{path})
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.BeginCommit(path); err != nil {
		t.Fatal(err)
	}
	for range maxReviewedWatchEvents {
		if !registry.deferEvent(t.Context(), path, 1, nil) {
			t.Fatal("queue filled early")
		}
	}
	delivered := make(chan bool, 1)
	go func() {
		delivered <- registry.deferEvent(t.Context(), path, 2, nil)
	}()
	if err := tx.Check(); err == nil || errors.Is(err, context.Canceled) {
		t.Fatal("overflow did not revoke the transaction")
	}
	if !registry.finish(tx) {
		t.Fatal("lost queued events")
	}
	first, ok := registry.nextReplay()
	if !ok || first.kind != 1 {
		t.Fatalf("first event = %+v, %v", first, ok)
	}
	if !<-delivered {
		t.Fatal("overflow event was dropped after space became available")
	}
	count, last := 1, first
	for {
		event, ok := registry.nextReplay()
		if !ok {
			break
		}
		count, last = count+1, event
	}
	if count != maxReviewedWatchEvents+1 || last.kind != 2 {
		t.Fatalf("replayed %d events; last = %+v", count, last)
	}
}

func TestReviewedWatchOrdersEventsArrivingDuringReplay(t *testing.T) {
	var registry reviewedWatchRegistry
	path := filepath.Join(t.TempDir(), "file")
	tx, err := registry.begin([]string{path})
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.BeginCommit(path); err != nil {
		t.Fatal(err)
	}
	registry.deferEvent(t.Context(), path, 1, nil)
	tx.EndCommit(path, true)
	if !registry.finish(tx) {
		t.Fatal("missing first event")
	}
	first, ok := registry.nextReplay()
	if !ok || first.kind != 1 {
		t.Fatalf("first event = %+v, %v", first, ok)
	}
	// The first event has been taken, but is not necessarily sent yet. The
	// next event must still wait behind it on the same owner.
	if !registry.deferEvent(t.Context(), path, 2, nil) {
		t.Fatal("later event bypassed replay")
	}
	next, ok := registry.nextReplay()
	if !ok || next.kind != 2 {
		t.Fatalf("later event = %+v, %v", next, ok)
	}
	if _, ok := registry.nextReplay(); ok {
		t.Fatal("unexpected extra event")
	}
	if registry.deferEvent(t.Context(), path, 3, nil) {
		t.Fatal("replay did not release the target")
	}
}

func TestReviewedWatchInvalidatesOtherChangesBeforeOrderedReplay(t *testing.T) {
	m, _, root := probeManager(t)
	target, unrelated := filepath.Join(root, "target.go"), filepath.Join(root, "config")
	const source = "package fixture\n"
	createFile(t, target, source)
	probeEditor(t, m, target, source)
	awaitLSP(t, func() bool { return m.AssistanceCapabilities(target).SynchronizedSource.DocumentID != "" })
	current := m.AssistanceCapabilities(target)
	before := current.SynchronizedContext
	tx, err := m.reviewWatch.begin([]string{target})
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.BeginCommit(target); err != nil {
		t.Fatal(err)
	}
	m.NotifyWatchedFilesChanged(t.Context(), target, 1)
	if !m.FileSynchronized(current.SynchronizedSource, before) || tx.Check() != nil {
		t.Fatal("the review's own replacement invalidated its producer before replay")
	}
	m.NotifyWatchedFilesChanged(t.Context(), unrelated, 2)
	_, after := m.ContextCursor(target)
	if after != before+1 || m.FileSynchronized(current.SynchronizedSource, before) || tx.Check() == nil {
		t.Fatalf("external change did not immediately revoke the review: %d to %d", before, after)
	}
	tx.EndCommit(target, true)
	// The manager's worker also replays once the review finishes, so read the
	// queued events before that.
	m.reviewWatch.mu.Lock()
	events := slices.Clone(tx.events)
	m.reviewWatch.mu.Unlock()
	drainReviewedWatch(&m.reviewWatch, tx)
	if len(events) != 2 || events[0].path != target || events[0].invalidated ||
		events[1].path != unrelated || !events[1].invalidated {
		t.Fatalf("ordered events or invalidation changed: %+v", events)
	}
}

func drainReviewedWatch(registry *reviewedWatchRegistry, tx *WatchTx) []reviewedWatchEvent {
	if !registry.finish(tx) {
		return nil
	}
	var out []reviewedWatchEvent
	for {
		event, ok := registry.nextReplay()
		if !ok {
			return out
		}
		out = append(out, event)
	}
}
