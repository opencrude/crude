// Package livedoc owns the open, shared documents of one workspace. Service
// keeps the canonical text, edits, undo, saves, reloads and unnamed buffers.
// The work that must read that text under the same lock lives here too:
// language-feature views (completion, inlay hints, semantic tokens, code
// actions, navigation), reviewed edits, derived insight and the integration of
// managed executions. The workspace actor composes the service; shells reach it
// through the core.
package livedoc
