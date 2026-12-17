package session

import "crude/agent/harness"

// Agents on an ACP account run their turns in an agent program. Installing
// the harness here makes every agent of every session able to, the main
// agent and its subagents alike.
func init() { harness.Install() }
