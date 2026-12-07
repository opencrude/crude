package catalog

import (
	"path/filepath"
	"regexp"
)

type diskPullPlatform struct {
	record   DiskPullPlatformRecord
	filename *regexp.Regexp
}

// DiskPullFiles returns the server's closed-file eligibility predicate for this
// launch. Env is the effective process environment. Files without a declared
// platform constraint remain eligible. The predicate does not affect server
// pushes or requests for documents the user opens.
func (s Server) DiskPullFiles(hostOS string, env func(string) string, settings map[string]any) func(string) bool {
	p := s.diskPullPlatform
	if p == nil {
		return func(string) bool { return true }
	}
	target := ""
	if len(p.record.SettingsEnvironment) > 0 {
		for _, key := range p.record.SettingsEnvironment {
			settings, _ = settings[key].(map[string]any)
		}
		target, _ = settings[p.record.Environment].(string)
	}
	if target == "" {
		target = env(p.record.Environment)
	}
	if target == "" {
		target = hostOS
	}
	return func(path string) bool {
		captures := p.filename.FindStringSubmatch(filepath.Base(path))
		return len(captures) == 0 || captures[1] == target || captures[1] == p.record.Aliases[target]
	}
}
