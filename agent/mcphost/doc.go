// Package mcphost is Crude's MCP server. An app such as Gemini or ChatGPT on
// the web connects to it and drives a Crude agent: the app's model is the
// agent's brain, and it calls the agent's own tools over the Model Context
// Protocol (MCP).
//
// A driven agent is an ordinary Crude agent. Its session shows in Crude's
// windows and keeps its history, and its tool calls run in Crude's turn loop
// with the same tools, approvals, transcript and settings as the tool calls
// of a model API. The person sets the server up as an account in Settings
// (an MCP client account) and chooses a connected client as a model, like
// any other model. Only an extra mark in Crude shows that an MCP client
// drives the agent.
package mcphost
