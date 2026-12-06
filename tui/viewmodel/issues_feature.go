package viewmodel

// issuesFeature holds the open operation issue and the queued ones.
type issuesFeature struct {
	owner   *operationIssueOwner
	pending []operationIssuePrompt
}
