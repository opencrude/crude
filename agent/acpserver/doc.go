// Package acpserver makes Crude an agent that other programs drive with the
// Agent Client Protocol (ACP). An editor or another agent program starts
// "crude --acp" and talks ACP on its standard input and output.
//
// The package adapts the transport only. It attaches to the Crude core like
// any other shell, so a session that an ACP client drives is an ordinary
// Crude session: it shows in Crude's own windows, keeps its history, and
// uses Crude's accounts, tools, approvals and settings. Transcript changes
// that the core publishes become ACP session updates, and Crude's pending
// decisions become ACP permission requests.
package acpserver
