package livedoc

import "crude/workspace/langserver"

// documentsOf returns the document service bound to manager.
func documentsOf(manager *langserver.Manager) *Service {
	if bound, ok := manager.Sources().(analysisSources); ok {
		return bound.s
	}
	return nil
}
