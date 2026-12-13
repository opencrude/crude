//go:build !windows

package winaccess

// Retry leaves non-Windows startup errors with the caller.
func Retry(string, error) bool { return false }
