package websearch

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"unicode"
)

// Mwmbl returns an array of highlighted text fragments, not HTML. It can
// return matches for a single generic word and ignore site: operators. Don't
// let those matches fill the result budget and end the race prematurely.
func searchMwmbl(ctx context.Context, endpoint, query string, limit int) ([]SearchResult, error) {
	type fragment struct {
		Value string `json:"value"`
	}
	var items []struct {
		URL     string     `json:"url"`
		Title   []fragment `json:"title"`
		Extract []fragment `json:"extract"`
	}
	if err := postJSON(ctx, "Mwmbl", http.MethodGet, endpoint+"?s="+url.QueryEscape(query), map[string]string{"User-Agent": searchUserAgent}, nil, &items); err != nil {
		return nil, err
	}
	if items == nil {
		return nil, errors.New("no result list in the Mwmbl response")
	}
	text := func(parts []fragment) string {
		var out strings.Builder
		for _, part := range parts {
			out.WriteString(part.Value)
		}
		return strings.Join(strings.Fields(out.String()), " ")
	}
	terms := strings.Fields(strings.ToLower(query))
	results := make([]SearchResult, 0, min(limit, len(items)))
	for _, item := range items {
		result := SearchResult{URL: item.URL, Title: text(item.Title), Description: text(item.Extract)}
		if !matchesMwmbl(terms, result) {
			continue
		}
		results = append(results, result)
		if len(results) == limit {
			break
		}
	}
	return results, nil
}

func matchesMwmbl(terms []string, result SearchResult) bool {
	u, err := url.Parse(result.URL)
	if err != nil || result.Title == "" || u.User != nil || u.Hostname() == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return false
	}
	host := strings.ToLower(u.Hostname())
	// Test whole words, not substrings: 'go' in 'Google' is not a match.
	words := make(map[string]bool)
	split := func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsNumber(r) && !unicode.IsMark(r) }
	for _, word := range strings.FieldsFunc(strings.ToLower(result.Title+" "+result.Description), split) {
		words[word] = true
	}
	for _, token := range terms {
		term, exclude := strings.CutPrefix(token, "-")
		if name, site := strings.CutPrefix(term, "site:"); site {
			domain, path, _ := strings.Cut(name, "/")
			matches := (host == domain || strings.HasSuffix(host, "."+domain)) && (path == "" || strings.HasPrefix(strings.ToLower(u.Path), "/"+path))
			if matches == exclude {
				return false
			}
			continue
		}
		for _, word := range strings.FieldsFunc(term, split) {
			if words[word] == exclude {
				return false
			}
		}
	}
	return true
}
