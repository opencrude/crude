package lspnav

import (
	"errors"
	"math"
	"net/url"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"crude/lsp/lspedit"
	"crude/types/insight"
)

// MaxSourceBytes bounds source text used to qualify navigation positions.
const MaxSourceBytes = 2 << 20

// ValidatePosition checks a bounded UTF-16 position against the exact source.
func ValidatePosition(text string, line, col int) error {
	if len(text) > MaxSourceBytes || line < 0 || col < 0 || line > math.MaxInt32 || col > math.MaxInt32 {
		return errors.New("navigation source or position exceeds its consumer bound")
	}
	_, err := lspedit.Offset(text, line, col)
	return err
}

// InsightRange converts a wire range to the neutral navigation projection.
func InsightRange(in Range) insight.LSPNavigationRange {
	return insight.LSPNavigationRange{
		Start: insight.LSPNavigationPosition{Line: in.Start.Line, Character: in.Start.Character},
		End:   insight.LSPNavigationPosition{Line: in.End.Line, Character: in.End.Character},
	}
}

// ValidateRange requires both endpoints to fit the source in ascending order.
func ValidateRange(text string, r insight.LSPNavigationRange) error {
	if err := ValidatePosition(text, r.Start.Line, r.Start.Character); err != nil {
		return err
	}
	if err := ValidatePosition(text, r.End.Line, r.End.Character); err != nil {
		return err
	}
	if PositionBefore(r.End, r.Start) {
		return errors.New("navigation range is reversed")
	}
	return nil
}

// PositionBefore compares positions by line first, then UTF-16 column.
func PositionBefore(a, b insight.LSPNavigationPosition) bool {
	return a.Line < b.Line || a.Line == b.Line && a.Character < b.Character
}

// Normalize qualifies parsed navigation targets without reading their files.
func Normalize(root, text string, response insight.LSPNavigationResponse, line, col int, includeDeclaration bool) (insight.LSPNavigation, error) {
	out := insight.LSPNavigation{
		Boundary: response.Boundary, WireVersion: response.WireVersion, Kind: response.Kind,
		Line: line, Col: col, IncludeDeclaration: includeDeclaration,
	}
	if response.Unsupported {
		if len(response.JSON) != 0 {
			return insight.LSPNavigation{}, errors.New("unsupported navigation response also contains target data")
		}
		out.Answer = insight.LSPNavigationUnsupported
		return out, nil
	}
	parsed, err := Parse(Kind(response.Kind), response.JSON)
	if err != nil {
		return insight.LSPNavigation{}, err
	}
	out.Answer = string(parsed.Answer)
	for _, target := range parsed.Targets {
		row := insight.LSPNavigationTarget{URI: target.URI, Range: InsightRange(target.Range),
			Selection: InsightRange(target.Selection), Link: target.Link}
		if target.Origin != nil {
			origin := InsightRange(*target.Origin)
			if err := ValidateRange(text, origin); err != nil {
				return insight.LSPNavigation{}, errors.New("navigation origin does not fit the exact original source")
			}
			row.Origin = &origin
		}
		path, err := URIPath(target.URI)
		if err != nil {
			row.UnavailableReason = err.Error()
		} else {
			row.Path = path
			rel, err := filepath.Rel(root, path)
			row.External = err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator))
		}
		out.Targets = append(out.Targets, row)
	}
	return out, nil
}

// URIPath authorizes only syntactically unambiguous, native, local
// regular-file candidates. It performs no I/O. External candidates are marked
// for explicit selection; a server cannot make listing read home or dependencies.
func URIPath(raw string) (string, error) {
	if raw == "" || len(raw) > MaxURIBytes || !utf8.ValidString(raw) || strings.IndexFunc(raw, unicode.IsControl) >= 0 || strings.Contains(raw, "#") {
		return "", errors.New("unsupported or oversized navigation URI")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "file" || u.Opaque != "" || u.User != nil ||
		u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawFragment != "" ||
		u.Host != "" && !strings.EqualFold(u.Host, "localhost") {
		return "", errors.New("navigation supports only local file URIs without authority, query or fragment")
	}
	if u.Path == "" || !utf8.ValidString(u.Path) || strings.IndexFunc(u.Path, unicode.IsControl) >= 0 || strings.Contains(u.Path, "\\") {
		return "", errors.New("invalid local navigation path")
	}
	path := filepath.FromSlash(u.Path)
	if trimmed := strings.TrimPrefix(path, string(filepath.Separator)); filepath.VolumeName(trimmed) != "" {
		path = trimmed
	}
	if !filepath.IsAbs(path) || strings.HasPrefix(path, string(filepath.Separator)+string(filepath.Separator)) {
		return "", errors.New("navigation path must be native absolute and host-local")
	}
	path = filepath.Clean(path)
	if len(path) > 4096 {
		return "", errors.New("navigation path exceeds its consumer bound")
	}
	return path, nil
}
