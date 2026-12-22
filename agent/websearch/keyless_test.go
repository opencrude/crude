package websearch

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestBraveResolvesOnlyResultTitlesInParallel(t *testing.T) {
	var calls atomic.Int32
	both := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.UserAgent(), "Crude") || strings.Contains(r.UserAgent(), "Mozilla") {
			t.Errorf("unexpected user agent: %s", r.UserAgent())
		}
		switch r.URL.Path {
		case "/search":
			if r.URL.Query().Get("q") != "kernel & Go" {
				t.Error("lost query")
			}
			fmt.Fprint(w, `<div class="snippet" data-type="web"><a href="/go/v1/first"><cite>host</cite><div class="search-snippet-title">io_uring(7)</div></a><div class="generic-snippet"><div class="content">Kernel <b>manual</b></div></div></div>
   <div class="snippet" data-type="cluster"><a class="title" href="https://irrelevant.example/">grep</a></div>
   <div class="snippet" data-type="web"><a href="/go/v1/second"><div class="search-snippet-title">Kernel docs</div></a></div>
   <div class="snippet"><a class="title" href="https://third.example/">Direct</a></div>
   <div class="snippet"><a class="title" href="/go/v1/extra">Beyond limit</a></div>`)
		case "/go/v1/first", "/go/v1/second":
			if calls.Add(1) == 2 {
				close(both)
			}
			select {
			case <-both:
			case <-r.Context().Done():
				return
			}
			fmt.Fprintf(w, `<a href="https://wrong.example/">unrelated</a><a class="destination" href="https://official.example/%s">target</a>`, strings.TrimPrefix(r.URL.Path, "/go/v1/"))
		default:
			t.Errorf("unexpected request: %s", r.URL.Path)
		}
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	hits, err := braveResults(ctx, server.URL, "kernel & Go", 3)
	if err != nil || len(hits) != 3 || hits[0].Title != "io_uring(7)" || hits[0].Description != "Kernel manual" || hits[0].URL != "https://official.example/first" || hits[1].URL != "https://official.example/second" || hits[2].URL != "https://third.example/" || calls.Load() != 2 {
		t.Fatalf("results %v, %v", hits, err)
	}
}

func TestFreeSearchDoesNotFollowLinksOrCountChallengesAsNoMatches(t *testing.T) {
	var visited atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/go/v1/link":
			http.Redirect(w, r, "/private", http.StatusFound)
		case "/private":
			visited.Store(true)
		case "/search":
			switch r.URL.Query().Get("q") {
			case "blocked":
				fmt.Fprint(w, `<form id="captcha">Verify</form>`)
			case "empty":
				fmt.Fprint(w, `<div class="no-results">No results</div>`)
			case "link":
				fmt.Fprint(w, `<div class="snippet"><a class="title" href="/go/v1/link">External</a></div>`)
			}
		}
	}))
	defer server.Close()
	for _, q := range []string{"blocked", "empty", "link"} {
		hits, err := braveResults(t.Context(), server.URL, q, 1)
		if len(hits) != 0 || (err == nil) != (q == "empty") || visited.Load() {
			t.Fatalf("%s: %v, %v, visited=%v", q, hits, err, visited.Load())
		}
	}
}

func TestKeylessIndexRejectsNoiseAndPreservesSiteConstraints(t *testing.T) {
	const query = "site:example.org Go index -ads"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("s") != query || r.Header.Get("Authorization") != "" {
			t.Error("wrong query or unexpected credentials")
		}
		fmt.Fprint(w, `[
  {"url":"https://wrongexample.org/","title":[{"value":"Go index"}]},
  {"url":"https://example.org/noise","title":[{"value":"Google index"}]},
  {"url":"https://example.org/ads","title":[{"value":"Go index ads"}]},
  {"url":"https://docs.example.org/page","title":[{"value":"Go "},{"value":"index","is_bold":true}],"extract":[{"value":"Go index - "},{"value":"A useful summary"}]}]`)
	}))
	defer server.Close()
	got, err := searchMwmbl(t.Context(), server.URL, query, 1)
	if err != nil || len(got) != 1 || got[0].URL != "https://docs.example.org/page" || got[0].Title != "Go index" {
		t.Fatalf("got %v, %v", got, err)
	}
	text := formatResults("query", got, []string{"mwmbl"}, nil)
	if strings.Count(text, "Go index") != 1 || !strings.Contains(text, "A useful summary") {
		t.Fatal(text)
	}
}

func TestSearchForbiddenOnlySuggestsReplacingAConfiguredKey(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer server.Close()
	_, keyless := searchMwmbl(t.Context(), server.URL, "query", 1)
	_, exa := exaSearch(t.Context(), server.URL, "test-key", "query", 1)
	_, brave := braveAPISearch(t.Context(), server.URL, "test-key", "query", 1)
	_, tavily := tavilySearch(t.Context(), server.URL, "test-key", "query", 1)
	for _, err := range []error{exa, brave, tavily} {
		if err == nil || !strings.Contains(err.Error(), "configured key") || strings.Contains(err.Error(), "test-key") {
			t.Errorf("missing or unsafe key guidance: %v", err)
		}
	}
	if keyless == nil || !strings.Contains(keyless.Error(), "403") || strings.Contains(keyless.Error(), "key") {
		t.Errorf("wrong keyless guidance: %v", keyless)
	}
}
