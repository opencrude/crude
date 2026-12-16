// Package panelchrome provides the shared chrome for the sidebar panels
// mounted beside the activity rail (Files, Agents, Terminals, Git).
//
// Every panel paints the same header (icon immediately followed by the
// search/commit field) and keeps the same body inset, so switching activities
// never shifts the content grid under the pointer.
package panelchrome
