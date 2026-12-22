package websearch

import (
	"net/url"
	"sort"
	"strings"
)

type searchHit struct {
	SearchResult
	key        string
	incidental bool
}

// Engines can ignore site: or its path. Apply unambiguous scopes before
// counting usable destinations, without rewriting the provider's query.
type searchSite struct {
	host, path string
	exclude    bool
}

type searchScope struct {
	sites []searchSite
	terms []string
}

func searchScopeFor(query string) searchScope {
	scope := searchScope{terms: strings.Fields(strings.ToLower(query))}
	scope.sites = searchSites(query)
	return scope
}

func (s searchScope) titleTerms() []string {
	var words []string
	for _, term := range s.terms {
		if !strings.HasPrefix(term, "site:") && !strings.HasPrefix(term, "-") {
			words = append(words, strings.Trim(term, `"`))
		}
	}
	return words
}

func searchSites(query string) []searchSite {
	if strings.ContainsAny(query, `|()`) {
		return nil
	}
	var sites []searchSite
	quoted := false
	for token := range strings.FieldsSeq(query) {
		if strings.Contains(token, `"`) {
			if strings.Count(token, `"`)%2 != 0 {
				quoted = !quoted
			}
			continue
		}
		if quoted {
			continue
		}
		if strings.EqualFold(token, "OR") {
			return nil
		}
		term, exclude := strings.CutPrefix(token, "-")
		op, value, ok := strings.Cut(term, ":")
		if !ok || !strings.EqualFold(op, "site") || strings.ContainsAny(value, "*?#") {
			continue
		}
		if !strings.Contains(value, "://") {
			value = "https://" + value
		}
		u, err := url.Parse(value)
		if err != nil || u.Hostname() == "" || u.User != nil || u.Port() != "" {
			continue
		}
		sites = append(sites, searchSite{strings.ToLower(u.Hostname()), u.Path, exclude})
	}
	return sites
}

func (s searchScope) matchesSite(u *url.URL) bool {
	if len(s.sites) == 0 {
		return true
	}
	host := strings.ToLower(u.Hostname())
	positive, included := false, false
	for _, site := range s.sites {
		match := (host == site.host || strings.HasSuffix(host, "."+site.host)) &&
			(site.path == "/" || strings.HasPrefix(u.Path, site.path))
		if site.exclude {
			if match {
				return false
			}
		} else {
			positive = true
			included = included || match
		}
	}
	return !positive || included
}

func (s searchScope) destination(r SearchResult) *url.URL {
	u, err := url.Parse(strings.TrimSpace(r.URL))
	if strings.TrimSpace(r.Title) == "" || err != nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") || !s.matchesSite(u) {
		return nil
	}
	return u
}

// A scoped index may include unrelated navigation links alongside its
// results. Keep them available, but rank bare links with no query evidence
// below matching pages. A request for the navigation page itself still wins.
func incidentalLink(terms []string, r SearchResult, u *url.URL) bool {
	if len(terms) == 0 || strings.TrimSpace(r.Description) != "" {
		return false
	}
	text := strings.ToLower(r.Title + " " + u.Path)
	for _, word := range terms {
		if strings.Contains(text, word) {
			return false
		}
	}
	return true
}

func secureResult(raw string) bool { return len(raw) >= 6 && strings.EqualFold(raw[:6], "https:") }

// This is an identity key only. Never synthesize a URL to display or fetch.
// Preserve path case, meaningful query parameters and nonstandard ports.
func destinationKey(u url.URL) string {
	u.Fragment, u.RawFragment = "", ""
	u.Host = strings.ToLower(u.Host)
	if u.Port() == "" {
		u.Scheme = ""
	}
	if u.Path == "" {
		u.Path = "/"
	}
	if u.RawQuery != "" {
		// Repeated empty AMP markers are sometimes emitted by HTML engines.
		for part := range strings.SplitSeq(u.RawQuery, "&") {
			if part != "amp=" {
				return u.String()
			}
		}
		u.RawQuery = ""
	}
	return u.String()
}

func (s searchScope) uniqueHits(results []SearchResult) []searchHit {
	var terms []string
	if len(s.sites) > 0 {
		terms = s.titleTerms()
	}
	seen := make(map[string]int)
	var hits []searchHit
	for _, r := range results {
		r.URL = strings.TrimSpace(r.URL)
		u := s.destination(r)
		if u == nil {
			continue
		}
		key := destinationKey(*u)
		if i, ok := seen[key]; ok {
			if secureResult(r.URL) && !secureResult(hits[i].URL) {
				hits[i].URL = r.URL
			}
			if hits[i].Description == "" && r.Description != "" {
				hits[i].Description = r.Description
				hits[i].incidental = false
			}
			continue
		}
		seen[key] = len(hits)
		hits = append(hits, searchHit{SearchResult: r, key: key, incidental: incidentalLink(terms, r, u)})
	}
	if len(terms) > 0 {
		sort.SliceStable(hits, func(i, j int) bool { return !hits[i].incidental && hits[j].incidental })
	}
	return hits
}
