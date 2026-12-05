// Package agentstate owns the live agent inventory and reduces agent events
// into transcript and turn state. Workspace and shell code supply events and
// consume detached snapshots; this package does not run agents or own tabs.
package agentstate
