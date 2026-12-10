package capability

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"unicode/utf8"
)

// MentionTarget names a single retained registration. It carries no settings,
// skill instructions, credentials or permission to activate it.
type MentionTarget struct {
	Kind     Kind   `json:"kind"`
	ID       string `json:"id"`
	Scope    Scope  `json:"scope"`
	Revision string `json:"revision"`
}

// Valid checks the shape of the target, not its existence or authority.
func (t MentionTarget) Valid() bool {
	if (t.Kind != KindSkill && t.Kind != KindMCP) || (t.Scope != ScopeApplication && t.Scope != ScopeWorkspace) ||
		t.ID == "" || len(t.ID) > 256 || !utf8.ValidString(t.ID) || strings.ContainsAny(t.ID, "\x00\r\n") ||
		len(t.Revision) != 2*sha256.Size {
		return false
	}
	_, err := hex.DecodeString(t.Revision)
	return err == nil
}

// MentionTarget takes the exact binding from a passive catalog row.
func (e Entry) MentionTarget() MentionTarget {
	return MentionTarget{Kind: e.Kind, ID: e.ID, Scope: e.Origin, Revision: e.MentionRevision}
}
