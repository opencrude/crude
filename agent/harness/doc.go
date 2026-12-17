// Package harness runs other agent programs ("harnesses") with the Agent
// Client Protocol (ACP). Crude is the ACP client: it starts the agent, gives
// it the prompts of a Crude session, answers its file, terminal and
// permission requests through Crude's own tools and approvals, and records
// its output as ordinary Crude transcript rows.
//
// Knowledge about individual agents is data: registry.json is a snapshot of
// the official ACP agent registry and launchers.json names the package
// runners that can start an agent from a package. Code in this package never
// names an agent.
package harness
