package websearch

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"crude/internal/network"

	"github.com/PuerkitoBio/goquery"
)

func braveResults(ctx context.Context, origin, query string, limit int) ([]SearchResult, error) {
	client := network.RouteOf(ctx).Client(15 * time.Second)
	defer client.CloseIdleConnections()
	// Only the search origin receives requests. Never visit a destination to
	// obtain its URL, even if a link confirmation changes into an HTTP redirect.
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	doc, err := getSearchHTML(ctx, client, "Brave", origin+"/search?q="+url.QueryEscape(query)+"&source=web", maxResponseBytes)
	if err != nil {
		return nil, err
	}
	var results []SearchResult
	seen := make(map[string]bool)
	doc.Find(`.snippet[data-type="web"], .snippet:not([data-type]), .result:not([data-type])`).EachWithBreak(func(_ int, s *goquery.Selection) bool {
		// The result title owns the link. A cluster of sitelinks below it can
		// point at unrelated pages on the same host.
		titleEl := s.Find(".search-snippet-title, a.title, .result-header a[href]").First()
		href, _ := titleEl.Closest("a[href]").Attr("href")
		title := strings.Join(strings.Fields(titleEl.Text()), " ")
		validLink := strings.HasPrefix(href, "/go/v1/") || strings.HasPrefix(href, "https://") || strings.HasPrefix(href, "http://")
		if title == "" || seen[href] || !validLink {
			return true
		}
		seen[href] = true
		desc := s.Find(".generic-snippet .content, .snippet-description, .result-description, p.description, p.snippet").First().Text()
		results = append(results, SearchResult{Title: title, URL: href, Description: strings.TrimSpace(desc)})
		return len(results) < limit
	})
	// Some result pages use same-origin link confirmations. Resolve only the
	// requested hits, concurrently on the existing transport. Preserve rank
	// rather than completion order, and do not guess from a shortened citation.
	var workers sync.WaitGroup
	for i, r := range results {
		if !strings.HasPrefix(r.URL, "/go/v1/") {
			continue
		}
		workers.Go(func() {
			results[i].URL = ""
			page, err := getSearchHTML(ctx, client, "Brave", origin+r.URL, maxResponseBytes/limit)
			if err == nil {
				results[i].URL, _ = page.Find("a.destination[href]").First().Attr("href")
			}
		})
	}
	workers.Wait()
	results = slices.DeleteFunc(results, func(r SearchResult) bool { return r.URL == "" })
	return checkedHTMLResults(doc, results)
}
