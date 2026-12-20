package workspace

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"

	"crude/agent/cleanroom"
	"crude/workspace/fileops"
	"crude/workspace/localhistory"
)

// CleanRoomStatus is the state of this folder's clean room.
type CleanRoomStatus struct {
	// Unavailable says why this computer cannot run clean rooms; empty when
	// it can.
	Unavailable string
	// State is missing, running or stopped.
	State string
	// Network is the network setting that the clean room was made with.
	Network string
	// AuditPath is the clean room's audit log on this computer.
	AuditPath string
}

// CleanRoomChange is one change of a clean room review.
type CleanRoomChange struct {
	Path           string
	Kind           string
	Added, Removed int
	Binary         bool
	// Conflict says why the change cannot come back; empty when it can.
	Conflict string
	// Sensitive says why the change needs a second look.
	Sensitive string
	// Diff is a unified diff of a text change.
	Diff string
}

// CleanRoomReview is the clean room's changes, checked against this folder.
type CleanRoomReview struct {
	// ID names this review for ApplyCleanRoomChanges.
	ID      string
	Changes []CleanRoomChange
	Skipped []cleanroom.Skipped
}

// CleanRoomApplied reports changes that came back from a clean room.
type CleanRoomApplied struct {
	Written, Removed int
	// LeftOut lists sensitive changes that the person did not include.
	LeftOut []string
	// Snapshot is the Local History snapshot from before the changes.
	Snapshot string
	// Backup is the folder that keeps the earlier files when this folder
	// has no Local History.
	Backup string
}

// errNoCleanRooms reports a workspace outside a core.
var errNoCleanRooms = errors.New("clean rooms are available only in a Crude core")

func cleanRoomHost() (*cleanroom.Host, error) {
	host := cleanroom.Default()
	if host == nil {
		return nil, errNoCleanRooms
	}
	return host, nil
}

// CleanRoomStatus reports this folder's clean room.
func (w *Workspace) CleanRoomStatus(ctx context.Context) CleanRoomStatus {
	host, err := cleanRoomHost()
	if err != nil {
		return CleanRoomStatus{Unavailable: err.Error(), State: string(cleanroom.MachineMissing)}
	}
	status := CleanRoomStatus{AuditPath: host.AuditPath(w.RootPath)}
	state, err := host.RoomState(ctx, w.RootPath)
	status.State = string(state)
	if err != nil {
		status.Unavailable = err.Error()
	}
	if state != cleanroom.MachineMissing {
		status.Network = host.RoomNetwork(w.RootPath)
	}
	return status
}

// ReviewCleanRoomChanges asks this folder's clean room for its changes and
// checks each one against the folder. The review stays until the next one.
func (w *Workspace) ReviewCleanRoomChanges(ctx context.Context) (CleanRoomReview, error) {
	host, err := cleanRoomHost()
	if err != nil {
		return CleanRoomReview{}, err
	}
	set, err := host.Changes(ctx, w.RootPath)
	if err != nil {
		return CleanRoomReview{}, err
	}
	review, err := cleanroom.ReviewChanges(w.RootPath, set)
	if err != nil {
		return CleanRoomReview{}, err
	}
	id, err := randomReviewID()
	if err != nil {
		return CleanRoomReview{}, err
	}
	w.cleanRoomMu.Lock()
	w.cleanRoomReview = &pendingCleanRoomReview{id: id, set: set, review: review}
	w.cleanRoomMu.Unlock()
	out := CleanRoomReview{ID: id, Skipped: review.Skipped}
	for _, item := range review.Items {
		out.Changes = append(out.Changes, CleanRoomChange{
			Path: item.Change.Path, Kind: item.Change.Kind, Added: item.Added, Removed: item.Removed,
			Binary: item.Binary, Conflict: item.Conflict, Sensitive: item.Sensitive, Diff: item.Diff,
		})
	}
	return out, nil
}

type pendingCleanRoomReview struct {
	id     string
	set    cleanroom.ChangeSet
	review cleanroom.Review
}

func randomReviewID() (string, error) {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

// ApplyCleanRoomChanges brings back the changes of a review that can come
// back. A sensitive change comes back only with sensitive. Before it writes,
// Crude checks every file again: if this folder changed after the review,
// nothing is written and the person reviews again. Files that change come
// back in one transaction, after a safety snapshot of their earlier bytes.
func (w *Workspace) ApplyCleanRoomChanges(ctx context.Context, reviewID string, sensitive bool) (CleanRoomApplied, error) {
	host, err := cleanRoomHost()
	if err != nil {
		return CleanRoomApplied{}, err
	}
	w.cleanRoomMu.Lock()
	pending := w.cleanRoomReview
	w.cleanRoomMu.Unlock()
	if pending == nil || pending.id != reviewID {
		return CleanRoomApplied{}, errors.New("the review is no longer current. Review the clean room's changes again")
	}
	again, err := cleanroom.ReviewChanges(w.RootPath, pending.set)
	if err != nil {
		return CleanRoomApplied{}, err
	}
	if !sameReview(pending.review, again) {
		return CleanRoomApplied{}, errors.New("files in this folder changed after the review. Review the clean room's changes again")
	}
	var applied CleanRoomApplied
	var edits []fileops.Edit
	var deletes []cleanroom.ReviewItem
	var executables []string
	before := map[string][]byte{}
	for _, item := range again.Ready() {
		if item.Sensitive != "" && !sensitive {
			applied.LeftOut = append(applied.LeftOut, item.Change.Path)
			continue
		}
		if item.Current != nil {
			before[item.Change.Path] = item.Current
		}
		switch item.Change.Kind {
		case cleanroom.ChangeDelete:
			deletes = append(deletes, item)
		case cleanroom.ChangeAdd:
			if item.Current != nil {
				continue // the same bytes are already here
			}
			if err := os.MkdirAll(filepath.Dir(item.Host), 0o755); err != nil {
				return CleanRoomApplied{}, err
			}
			edits = append(edits, fileops.Edit{Path: item.Host, NewContent: string(item.Change.Data), Create: true})
		case cleanroom.ChangeModify:
			edits = append(edits, fileops.Edit{Path: item.Host, OldContent: string(item.Current), NewContent: string(item.Change.Data)})
		}
		if item.Change.Executable && item.Change.Kind != cleanroom.ChangeDelete {
			executables = append(executables, item.Host)
		}
	}
	if len(edits) == 0 && len(deletes) == 0 {
		return applied, nil
	}
	if len(before) > 0 {
		if w.LocalHistory != nil {
			paths := slices.Sorted(maps.Keys(before))
			snapshot, err := w.LocalHistory.Snapshot(ctx, localhistory.SnapshotOptions{Kind: "safety", Label: "Before clean room changes", IncludePaths: paths, DisableGitIgnore: true})
			if err != nil {
				return CleanRoomApplied{}, fmt.Errorf("keep a safety copy before the changes: %w", err)
			}
			applied.Snapshot = snapshot.ID
		} else {
			if applied.Backup, err = host.Backup(w.RootPath, before); err != nil {
				return CleanRoomApplied{}, fmt.Errorf("keep a safety copy before the changes: %w", err)
			}
		}
	}
	if len(edits) > 0 {
		if result := w.FileOps.ApplyWorkspaceEdit(edits); result.Err != nil {
			return applied, fmt.Errorf("bring the changes back: %w", result.Err)
		}
		applied.Written = len(edits)
	}
	if runtime.GOOS != "windows" {
		for _, name := range executables {
			if info, err := os.Stat(name); err == nil {
				_ = os.Chmod(name, info.Mode().Perm()|0o111)
			}
		}
	}
	for _, item := range deletes {
		current, err := os.ReadFile(item.Host)
		if err != nil || hashOf(current) != item.Change.Base {
			return applied, fmt.Errorf("%s changed in this folder during the changes; Crude left it as it is", item.Change.Path)
		}
		if result := w.FileOps.DeletePath(item.Host); result.Err != nil {
			return applied, fmt.Errorf("remove %s: %w", item.Change.Path, result.Err)
		}
		applied.Removed++
	}
	w.cleanRoomMu.Lock()
	if w.cleanRoomReview == pending {
		w.cleanRoomReview = nil
	}
	w.cleanRoomMu.Unlock()
	return applied, nil
}

// sameReview reports whether two reviews of one change set found the same
// conflicts for the same files.
func sameReview(a, b cleanroom.Review) bool {
	if len(a.Items) != len(b.Items) {
		return false
	}
	for i := range a.Items {
		x, y := a.Items[i], b.Items[i]
		if x.Change.Path != y.Change.Path || x.Conflict != y.Conflict || string(x.Current) != string(y.Current) || (x.Current == nil) != (y.Current == nil) {
			return false
		}
	}
	return true
}

func hashOf(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// DiscardCleanRoom deletes this folder's clean room with every change in it.
func (w *Workspace) DiscardCleanRoom(ctx context.Context) error {
	host, err := cleanRoomHost()
	if err != nil {
		return err
	}
	w.cleanRoomMu.Lock()
	w.cleanRoomReview = nil
	w.cleanRoomMu.Unlock()
	if err := host.Discard(ctx, w.RootPath); err != nil && !errors.Is(err, cleanroom.ErrNoRoom) {
		return err
	}
	return nil
}
