package setting

import "crude/agent/provider"

const (
	// ErrandRoleID identifies the existing workspace helper in saved roles and
	// sessions. The role's display name does not change that identity.
	ErrandRoleID = "errand"
	ErrandName   = "Errand"

	// AgentInheritMain is the ordinary role marker for following Main Agent.
	AgentInheritMain = "main"
)

// AgentNameForRole keeps the role label, not a generated personal name, for
// Errand. Distinct Errands still have distinct agent and session IDs.
func AgentNameForRole(role, name string) string {
	if role == ErrandRoleID {
		return ErrandName
	}
	return name
}

// InheritRoleModel resolves the defaults used by ordinary delegatable roles.
// Their existing inheritance mode can keep the parent's model on a different
// account. Independent background jobs use InheritAgentModel instead.
func InheritRoleModel(account, model, parentAccount, parentModel string) (string, string) {
	if account == "" {
		account = parentAccount
	}
	if model == "" {
		model = parentModel
	}
	return account, model
}

// InheritAgentModel resolves a job's sparse account/model override. A different
// account must select a model on that account; model IDs are not portable.
func InheritAgentModel(account, model, parentAccount, parentModel string) (string, string) {
	if account == "" {
		account = parentAccount
	}
	if model == "" && account == parentAccount {
		model = parentModel
	}
	return account, model
}

// Background roles that can use a ChatGPT account's own models.
const (
	MemoryRoleID     = "memory"
	AutoReviewRoleID = "auto-review"
)

// CodexRoleModel is the model a background role uses on a ChatGPT account
// when the role has no model of its own: the model the Codex client uses for
// the same work. Errand and the Memory Agent use the Terra-class model, Auto
// Review uses the approval review model. It is empty for other accounts and
// roles, and when the account's model list does not offer the model.
func CodexRoleModel(role string, account provider.Account) string {
	if !provider.IsCodexAccount(account) {
		return ""
	}
	model := ""
	switch role {
	case ErrandRoleID, MemoryRoleID:
		model = provider.CodexBackgroundModel
	case AutoReviewRoleID:
		model = provider.CodexAutoReviewModel
	}
	if model == "" || !provider.CodexModelOffered(account, model) {
		return ""
	}
	return model
}

// CodexRoleDefaultName names the source of a CodexRoleModel in Settings.
const CodexRoleDefaultName = "ChatGPT default"
