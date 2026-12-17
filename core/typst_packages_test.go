package core

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"crude/internal/typstpkg"
)

type typstTransport func(*http.Request) (*http.Response, error)

func (f typstTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestTypstArchiveDownload(t *testing.T) {
	const name = "sample-1.0.0.tar.gz"
	for _, tc := range []struct {
		status int
		size   int64
		body   string
	}{
		{200, 3, "abc"},
		{302, 0, ""},
		{404, -1, "private server message"},
		{200, typstpkg.MaxArchive + 1, ""},
		{200, -1, strings.Repeat("X", typstpkg.MaxArchive+1)},
	} {
		requests := 0
		client := &http.Client{Transport: typstTransport(func(r *http.Request) (*http.Response, error) {
			requests++
			if r.Method != "GET" || r.URL.String() != "https://packages.typst.org/preview/"+name || r.Body != nil || r.Header.Get("Accept-Encoding") != "identity" {
				t.Fatalf("unexpected registry request: %s %s", r.Method, r.URL)
			}
			return &http.Response{StatusCode: tc.status, ContentLength: tc.size, Body: io.NopCloser(strings.NewReader(tc.body)),
				Header: http.Header{"Location": []string{"https://example.invalid/"}}}, nil
		})}
		data, err := downloadTypstArchive(t.Context(), client, name)
		if requests != 1 {
			t.Fatalf("sent %d requests", requests)
		}
		if tc.body == "abc" {
			if err != nil || string(data) != "abc" {
				t.Fatal(string(data), err)
			}
		} else if err == nil || data != nil || strings.Contains(err.Error(), "private server message") {
			t.Fatalf("status %d size %d returned %d bytes: %v", tc.status, tc.size, len(data), err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	client := &http.Client{Transport: typstTransport(func(r *http.Request) (*http.Response, error) {
		cancel()
		return nil, r.Context().Err()
	})}
	if _, err := downloadTypstArchive(ctx, client, name); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
