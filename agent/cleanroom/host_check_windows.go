package cleanroom

// virtualizationAvailable leaves the check to microsandbox's doctor command:
// it knows how to read the state of Windows Hypervisor Platform.
func virtualizationAvailable() error { return nil }
