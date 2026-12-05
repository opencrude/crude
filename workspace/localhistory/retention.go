package localhistory

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func (s *Store) VerifyAll(ctx context.Context) error {
	if err := s.beginOperation(); err != nil {
		return err
	}
	defer s.endOperation()
	s.mu.Lock()
	defer s.mu.Unlock()
	unlock, err := s.lockMutation(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	records, err := s.timeline(-1)
	if err != nil {
		return err
	}
	for _, record := range records {
		if err := s.verify(ctx, record.ID); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) Prune(ctx context.Context, policy RetentionPolicy) (PruneResult, error) {
	if err := s.beginOperation(); err != nil {
		return PruneResult{}, err
	}
	defer s.endOperation()
	s.mu.Lock()
	defer s.mu.Unlock()
	unlock, err := s.lockMutation(ctx)
	if err != nil {
		return PruneResult{}, err
	}
	defer unlock()
	before, err := s.stats()
	if err != nil {
		return PruneResult{}, err
	}
	records, err := s.timeline(-1)
	if err != nil {
		return PruneResult{}, err
	}
	protected, err := s.protectedSnapshots(ctx)
	if err != nil {
		return PruneResult{}, err
	}
	if len(records) <= 1 {
		return PruneResult{}, nil
	}
	keep := make(map[string]bool, len(protected)+1)
	for id := range protected {
		keep[id] = true
	}
	keep[records[0].ID] = true
	now := time.Now()
	if policy.KeepHours > 0 {
		cutoff := now.Add(-time.Duration(policy.KeepHours) * time.Hour).UnixNano()
		for _, record := range records {
			if record.CreatedAt >= cutoff {
				keep[record.ID] = true
			}
		}
	}
	if policy.KeepDaily > 0 {
		days := make(map[string]bool)
		for _, record := range records {
			day := time.Unix(0, record.CreatedAt).Local().Format("2006-01-02")
			if !days[day] && len(days) < policy.KeepDaily {
				keep[record.ID] = true
				days[day] = true
			}
		}
	}
	if policy.MaxSnapshots > 0 {
		bounded := make(map[string]bool, max(policy.MaxSnapshots, len(protected)))
		for id := range protected {
			bounded[id] = true
		}
		bounded[records[0].ID] = true
		for _, record := range records {
			if keep[record.ID] && len(bounded) < policy.MaxSnapshots {
				bounded[record.ID] = true
			}
		}
		for _, record := range records {
			if len(bounded) < policy.MaxSnapshots {
				bounded[record.ID] = true
			}
		}
		keep = bounded
	}
	var remove []string
	for _, record := range records {
		if !keep[record.ID] {
			remove = append(remove, record.ID)
		}
	}
	var result PruneResult
	removed := make(map[string]bool, len(remove))
	current := before
	if len(remove) > 0 {
		if current, err = s.removeSnapshots(ctx, remove, &result); err != nil {
			return PruneResult{}, err
		}
		for _, id := range remove {
			removed[id] = true
		}
	}
	// Content-addressed objects are shared, so a snapshot's logical size cannot
	// predict the physical bytes it frees. Over budget, remove the oldest
	// unprotected generations in shrinking batches and measure after each
	// collection, so the newest history survives instead of every generation.
	for policy.BudgetBytes > 0 && current.PhysicalBytes > policy.BudgetBytes {
		var candidates []string
		for index := len(records) - 1; index > 0; index-- {
			if id := records[index].ID; !protected[id] && !removed[id] {
				candidates = append(candidates, id)
			}
		}
		if len(candidates) == 0 {
			break
		}
		batch := candidates[:max(1, len(candidates)/4)]
		if current, err = s.removeSnapshots(ctx, batch, &result); err != nil {
			return PruneResult{}, err
		}
		for _, id := range batch {
			removed[id] = true
		}
	}
	if result.RemovedSnapshots == 0 {
		return PruneResult{}, nil
	}
	result.FreedBytes = max64(0, before.PhysicalBytes-current.PhysicalBytes)
	_, _ = s.db.Exec(`INSERT INTO history_retention_runs(created_at,removed_snapshots,removed_objects,freed_bytes) VALUES(?,?,?,?)`,
		time.Now().UnixNano(), result.RemovedSnapshots, result.RemovedObjects, result.FreedBytes)
	return result, nil
}

// removeSnapshots deletes unprotected generations, one transaction each, so
// any other store user waits for at most one generation. It then collects
// unreferenced objects and path names and returns the measured store size.
func (s *Store) removeSnapshots(ctx context.Context, ids []string, result *PruneResult) (Stats, error) {
	for _, id := range ids {
		if err := s.removeSnapshot(ctx, id); err != nil {
			return Stats{}, err
		}
		_ = os.Remove(filepath.Join(s.root, "manifests", id+".json"))
		s.forgetVerifiedSnapshots([]string{id})
		result.RemovedSnapshots++
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM history_index_paths WHERE path_id NOT IN (SELECT path_id FROM history_snapshot_paths)`); err != nil {
		return Stats{}, err
	}
	if err := s.removeStalePlans(); err != nil {
		return Stats{}, err
	}
	removedObjects, err := s.collectGarbage(ctx)
	result.RemovedObjects += removedObjects
	if err != nil {
		return Stats{}, err
	}
	return s.stats()
}

func (s *Store) removeSnapshot(ctx context.Context, id string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `DELETE FROM history_message_scopes WHERE state='closed' AND (before_snapshot_id=? OR after_snapshot_id=?)`, id, id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM history_restore_events WHERE notified=1 AND (target_snapshot_id=? OR safety_snapshot_id=? OR after_snapshot_id=?)`, id, id, id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM history_snapshots WHERE snapshot_id=?`, id); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) removeStalePlans() error {
	rows, err := s.db.Query(`SELECT plan_id FROM history_restore_plans WHERE target_snapshot_id NOT IN (SELECT snapshot_id FROM history_snapshots)`)
	if err != nil {
		return err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, id := range ids {
		if _, err := s.db.Exec(`DELETE FROM history_restore_plans WHERE plan_id=?`, id); err != nil {
			return err
		}
		_ = os.Remove(filepath.Join(s.root, "plans", id+".json"))
	}
	return nil
}

func (s *Store) protectedSnapshots(ctx context.Context) (map[string]bool, error) {
	protected, err := s.executionSafetySnapshots(ctx)
	if err != nil {
		return nil, err
	}
	retained, err := s.retainedSafetySnapshots(ctx)
	if err != nil {
		return nil, err
	}
	for id := range retained {
		protected[id] = true
	}
	queries := []string{
		`SELECT before_snapshot_id FROM history_message_scopes WHERE state<>'closed' UNION SELECT after_snapshot_id FROM history_message_scopes WHERE state<>'closed' AND after_snapshot_id<>''`,
		`SELECT target_snapshot_id FROM history_restore_plans WHERE state='preview'`,
		`SELECT safety_snapshot_id FROM history_restore_transactions WHERE state IN ('applying','conflicted')`,
		`SELECT target_snapshot_id FROM history_restore_events WHERE notified=0 UNION SELECT safety_snapshot_id FROM history_restore_events WHERE notified=0 UNION SELECT after_snapshot_id FROM history_restore_events WHERE notified=0`,
	}
	for _, query := range queries {
		rows, err := s.db.Query(query)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return nil, err
			}
			if id != "" {
				protected[id] = true
			}
		}
		if err := rows.Close(); err != nil {
			return nil, err
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	return protected, nil
}

// Execution receipts outlive their closed message scopes. Retain their safety
// snapshots from the existing operation journal, including interrupted effects
// whose prepared status becomes ambiguous on restart. Only an aborted operation
// relinquishes this evidence; ordinary closed scopes still follow retention.
func (s *Store) executionSafetySnapshots(ctx context.Context) (map[string]bool, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT o.operation_id,o.status,
COALESCE(s.before_snapshot_id,''),COALESCE(s.after_snapshot_id,''),COALESCE(s.state,'')
FROM history_agent_operations o
LEFT JOIN history_message_scopes s ON s.session_id=o.session_id AND s.message_id=o.message_id
WHERE o.source IN ('execution_apply','execution_undo') AND o.status<>'aborted'`)
	if err != nil {
		return nil, err
	}
	protected := make(map[string]bool)
	for rows.Next() {
		var operation, status, before, after, state string
		if err := rows.Scan(&operation, &status, &before, &after, &state); err != nil {
			_ = rows.Close()
			return nil, err
		}
		if (status != "prepared" && status != "committed" && status != "ambiguous") ||
			(state != "active" && state != "interrupted" && state != "closed") ||
			!validID(before) || (after != "" && !validID(after)) || (state == "closed" && after == "") {
			_ = rows.Close()
			return nil, fmt.Errorf("localhistory: execution safety scope unavailable for %s", operation)
		}
		protected[before] = true
		if after != "" {
			protected[after] = true
		}
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// Validate before deleting any history. Missing index/immutable data is not
	// permission to prune further or silently forget the operation's evidence.
	for id := range protected {
		var indexed bool
		if err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM history_snapshots WHERE snapshot_id=?)`, id).Scan(&indexed); err != nil {
			return nil, err
		}
		if !indexed {
			return nil, fmt.Errorf("localhistory: execution safety snapshot %s is not indexed", id)
		}
		if err := s.verifyEvidence(ctx, id); err != nil {
			return nil, fmt.Errorf("localhistory: execution safety snapshot %s: %w", id, err)
		}
	}
	return protected, nil
}

func (s *Store) collectGarbage(ctx context.Context) (int, error) {
	records, err := s.timeline(-1)
	if err != nil {
		return 0, err
	}
	files := make(map[string]bool)
	chunks := make(map[string]bool)
	for _, record := range records {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		manifest, err := s.LoadManifest(record.ID)
		if err != nil {
			return 0, err
		}
		for _, entry := range manifest.Entries {
			if entry.Type != EntryFile || files[entry.Hash] {
				continue
			}
			files[entry.Hash] = true
			obj, err := s.verifiedFileObject(entry.Hash)
			if err != nil {
				return 0, err
			}
			for _, chunk := range obj.Chunks {
				chunks[chunk.Hash] = true
			}
		}
	}
	planEntries, err := os.ReadDir(filepath.Join(s.root, "plans"))
	if err != nil {
		return 0, err
	}
	for _, entry := range planEntries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".json" {
			continue
		}
		plan, err := s.LoadPlan(strings.TrimSuffix(entry.Name(), ".json"))
		if err != nil {
			return 0, err
		}
		for _, change := range plan.Changes {
			for _, target := range []*Entry{change.Target, change.ExactTarget} {
				if target == nil || target.Type != EntryFile || files[target.Hash] {
					continue
				}
				files[target.Hash] = true
				obj, err := s.verifiedFileObject(target.Hash)
				if err != nil {
					return 0, err
				}
				for _, chunk := range obj.Chunks {
					chunks[chunk.Hash] = true
				}
			}
		}
	}
	rows, err := s.db.Query(`SELECT before_entry,after_entry FROM history_agent_operation_paths`)
	if err != nil {
		return 0, err
	}
	for rows.Next() {
		var beforeJSON, afterJSON string
		if err := rows.Scan(&beforeJSON, &afterJSON); err != nil {
			_ = rows.Close()
			return 0, err
		}
		for _, encoded := range []string{beforeJSON, afterJSON} {
			entry, err := unmarshalOptionalEntry(encoded)
			if err != nil {
				_ = rows.Close()
				return 0, err
			}
			if entry == nil || entry.Type != EntryFile || files[entry.Hash] {
				continue
			}
			files[entry.Hash] = true
			object, err := s.verifiedFileObject(entry.Hash)
			if err != nil {
				_ = rows.Close()
				return 0, err
			}
			for _, chunk := range object.Chunks {
				chunks[chunk.Hash] = true
			}
		}
	}
	if err := rows.Close(); err != nil {
		return 0, err
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	removed, err := removeUnreferenced(filepath.Join(s.root, "objects", "files"), ".json", files)
	s.retainVerifiedObjects(files)
	if err != nil {
		return removed, err
	}
	chunkRemoved, err := removeUnreferenced(filepath.Join(s.root, "objects", "chunks"), "", chunks)
	return removed + chunkRemoved, err
}

func removeUnreferenced(root, suffix string, keep map[string]bool) (int, error) {
	removed := 0
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		name := strings.TrimSuffix(entry.Name(), suffix)
		if !keep[name] {
			if err := os.Remove(path); err != nil {
				return err
			}
			removed++
		}
		return nil
	})
	return removed, err
}

func max64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}
