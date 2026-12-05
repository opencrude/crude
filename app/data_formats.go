package app

import (
	"crude/agent/sessiondb"
	"crude/app/internal/dataupdate"
	"crude/workspace/localhistory"
)

// dataStores maps profile paths to the formats owned by their packages.
func dataStores() []dataupdate.Store {
	return []dataupdate.Store{
		{Name: "Sessions and workspaces", Format: sessiondb.Format, Patterns: []string{
			"sessions/*.db", "sessions/*/subagents/*.db",
			"workspaces/*/workspace.db", "workspaces/*/sessions/*.db", "workspaces/*/sessions/*/subagents/*.db",
			"deleted-workspaces/*/data/workspace.db", "deleted-workspaces/*/data/sessions/*.db", "deleted-workspaces/*/data/sessions/*/subagents/*.db",
		}},
		{Name: "Local History", Format: localhistory.Format, Lock: localhistory.LockDataUpdate, Patterns: []string{
			"workspaces/*/local-history/history.db", "deleted-workspaces/*/data/local-history/history.db",
			"workspaces/*/execution-history/*/history.db", "deleted-workspaces/*/data/execution-history/*/history.db",
		}},
	}
}
