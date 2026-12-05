package lspedit

import (
	"errors"
	"net/url"
	"path/filepath"
	"strings"
)

// TargetPath converts the file URI of a reviewed edit target to a clean
// absolute path inside root. It refuses remote URIs, paths outside the
// workspace and Git administration data, so a provider cannot aim a reviewed
// edit at anything a user could not review.
func TargetPath(root, raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "file" || u.User != nil || u.Opaque != "" || u.RawQuery != "" ||
		u.Fragment != "" || u.Host != "" && !strings.EqualFold(u.Host, "localhost") {
		return "", errors.New("review requires a local file URI")
	}
	path := filepath.FromSlash(u.Path)
	if native := strings.TrimPrefix(path, string(filepath.Separator)); filepath.VolumeName(native) != "" {
		path = native
	}
	if !filepath.IsAbs(path) || strings.ContainsRune(path, 0) {
		return "", errors.New("review requires an absolute file path")
	}
	path = filepath.Clean(path)
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", errors.New("reviewed target is outside the workspace")
	}
	for part := range strings.SplitSeq(rel, string(filepath.Separator)) {
		if strings.EqualFold(part, ".git") {
			return "", errors.New("reviewed edits cannot target Git administration data")
		}
	}
	return path, nil
}
