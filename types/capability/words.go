package capability

import (
	"slices"
	"strings"
)

// PublicCatalog reports an unchanged built-in source. Never send the names
// of repositories from private catalogs to a public metadata service.
func (s SourceConfig) PublicCatalog() bool {
	if !s.Builtin || s.Disabled {
		return false
	}
	preset, ok := DefaultSources()[s.ID]
	return ok && preset.Kind == s.Kind && preset.Location == s.Location && preset.Revision == s.Revision
}

// Standing is what a person has to know about a skill or a server at a
// glance. Every list of them uses the same words.
type Standing struct {
	Word string
	// Attention means that the person has to do something first.
	Attention bool
	// Failed means that it does not work.
	Failed bool
	// Live means that agents use it now.
	Live bool
}

// StandingOf names the state of entry. An entry that is only found in a
// source has none, unless it cannot run here.
func StandingOf(entry Entry) Standing {
	switch entry.State {
	case "unsupported":
		return Standing{Word: "Does not work here"}
	case "setup required":
		return Standing{Word: "Needs setup", Attention: true}
	case "approval required":
		return Standing{Word: "Needs approval", Attention: true}
	case "needs sign-in":
		return Standing{Word: "Needs sign-in", Attention: true}
	case "failed", "unavailable":
		return Standing{Word: "Failed", Failed: true}
	case "connected":
		return Standing{Word: "Connected", Live: true}
	}
	switch {
	case !entry.Installed:
		return Standing{}
	case entry.State == "disabled", entry.Mode == "disabled":
		return Standing{Word: "Off"}
	case entry.State == "disconnected":
		return Standing{Word: "Disconnected"}
	case entry.Kind == KindSkill && (entry.Mode == "" || entry.Mode == "automatic"):
		return Standing{Word: "Automatic"}
	case entry.Kind == KindSkill:
		return Standing{Word: "When asked"}
	}
	return Standing{Word: "Ready"} // it starts when an agent needs it
}

// PublisherName names who made an entry. A registry names a server by its
// publisher's domain, written backwards: "com.example.docs/search" comes from
// docs.example.com.
func PublisherName(entry Entry) string {
	namespace, _, qualified := strings.Cut(entry.Publisher, "/")
	if entry.Kind != KindMCP || !qualified || !strings.Contains(namespace, ".") {
		return entry.Publisher
	}
	labels := strings.Split(namespace, ".")
	slices.Reverse(labels)
	return strings.Join(labels, ".")
}
