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
	scope := searchScopeFor(query)
	title := strings.Join(scope.titleTerms(), " ")
	results := make([]SearchResult, 0, min(limit, len(items)))
	foundTitle := false
	for _, item := range items {
		result := SearchResult{URL: item.URL, Title: text(item.Title)}
		exact := !foundTitle && strings.EqualFold(result.Title, title)
		if len(results) == limit && !exact {
			continue
		}
		result.Description = text(item.Extract)
		if !scope.matchesMwmbl(result) {
			continue
		}
		// Prefer the work itself over similarly named derivatives, even
		// when the requested limit is one. Preserve all other relative ranks.
		if len(results) < limit {
			results = append(results, result)
		}
		if exact {
			copy(results[1:], results)
			results[0], foundTitle = result, true
		}
		if len(results) == limit && foundTitle {
			break
		}
	}
	return results, nil
}

func (s searchScope) matchesMwmbl(result SearchResult) bool {
	if s.destination(result) == nil {
		return false
	}
	// Test whole words, not substrings: 'go' in 'Google' is not a match.
	words := make(map[string]bool)
	split := func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsNumber(r) && !unicode.IsMark(r) }
	for _, word := range strings.FieldsFunc(strings.ToLower(result.Title+" "+result.Description), split) {
		words[word] = true
	}
	for _, token := range s.terms {
		term, exclude := strings.CutPrefix(token, "-")
		if strings.HasPrefix(term, "site:") {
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
