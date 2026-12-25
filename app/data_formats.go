package app

import (
	"crude/agent/sessiondb"
	"crude/agent/worktree"
	"crude/app/internal/dataupdate"
	"crude/workspace/localhistory"
)

// dataStores maps profile paths to the formats owned by their packages.
func dataStores() []dataupdate.Store {
	return []dataupdate.Store{
		{Name: "Sessions", Session: true, Format: sessiondb.Format, Patterns: []string{
			"sessions/*.db", "sessions/*/subagents/*.db",
			"workspaces/*/sessions/*.db", "workspaces/*/sessions/*/subagents/*.db",
			"deleted-workspaces/*/data/sessions/*.db", "deleted-workspaces/*/data/sessions/*/subagents/*.db",
		}},
		{Name: "Workspaces", Format: sessiondb.Format, Patterns: []string{
			"workspaces/*/workspace.db", "deleted-workspaces/*/data/workspace.db",
		}},
		{Name: "Local History", Format: localhistory.Format, Lock: localhistory.LockDataUpdate, Patterns: []string{
			"workspaces/*/local-history/history.db", "deleted-workspaces/*/data/local-history/history.db",
			"workspaces/*/execution-history/*/history.db", "deleted-workspaces/*/data/execution-history/*/history.db",
		}},
		{Name: "Saved worktrees", Files: &dataupdate.FileFormat{Current: worktree.FormatVersion, Version: worktree.RecordVersion, Update: worktree.UpdateRecord}, Patterns: []string{
			"workspaces/*/executions/*.json", "deleted-workspaces/*/data/executions/*.json",
		}},
	}
}
