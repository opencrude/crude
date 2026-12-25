package setting

import "crude/agent/provider"

// Model types of Auto Review. Empty is
// Automatic: the account's model list decides, and an unmarked model uses chat.
const (
	ModelTypeAutomatic = provider.ModelTypeAutomatic
	ModelTypeChat      = provider.ModelTypeChat
	ModelTypeDecision  = provider.ModelTypeDecision
)

// ValidModelType reports whether the value is a supported model type.
func ValidModelType(value string) bool {
	return value == ModelTypeAutomatic || value == ModelTypeChat || value == ModelTypeDecision
}
