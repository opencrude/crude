package webpage

import (
	"bytes"
	"compress/gzip"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/charmbracelet/x/ansi/kitty"
)

func gzipped(t *testing.T, body string) []byte {
	t.Helper()
	var b bytes.Buffer
	zw := gzip.NewWriter(&b)
	_, _ = zw.Write([]byte(body))
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// embeddedSite is the page as this build has it.
func embeddedSite() siteFiles { return New(func() []File { return nil }).load() }

func testSite(t *testing.T, withBundle bool) siteFiles {
	t.Helper()
	static := fstest.MapFS{
		"index.html":   {Data: []byte("<!doctype html><title>Crude</title>")},
		"missing.html": {Data: []byte("<!doctype html><p>No browser client in this build.</p>")},
		"crude.js":     {Data: []byte("export {}")},
		".hidden":      {Data: []byte("never served")},
	}
	dist := fstest.MapFS{".gitkeep": {}}
	if withBundle {
		dist["crude.wasm.gz"] = &fstest.MapFile{Data: gzipped(t, "\x00asm wasm bytes")}
		dist["ghostty-web.js.gz"] = &fstest.MapFile{Data: gzipped(t, "export const ghostty = 1")}
		dist["wasm_exec.js"] = &fstest.MapFile{Data: []byte("// go runtime")}
		dist[GhosttyStub] = &fstest.MapFile{Data: []byte("export default {}")}
	}
	return loadSite(static, dist, nil)
}

func get(s siteFiles, method, target string, header http.Header) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, target, nil)
	r.Host = "phone.example.ts.net"
	maps.Copy(r.Header, header)
	w := httptest.NewRecorder()
	s.serve(w, r, r.URL.Path)
	return w
}

func TestPageWithoutBundleExplainsItself(t *testing.T) {
	s := testSite(t, false)
	if s.complete {
		t.Fatal("a site without the bundle reports complete")
	}
	w := get(s, http.MethodGet, "/", nil)
	if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "No browser client") {
		t.Fatalf("root without bundle: %d %q", w.Code, w.Body)
	}
	if w := get(s, http.MethodGet, "/crude.wasm", nil); w.Code != http.StatusNotFound {
		t.Fatalf("missing wasm: %d", w.Code)
	}
}

func TestPageWithBundle(t *testing.T) {
	s := testSite(t, true)
	if !s.complete {
		t.Fatal("a site with the bundle reports incomplete")
	}
	w := get(s, http.MethodGet, "/", nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "<title>Crude</title>") ||
		w.Header().Get("Content-Type") != "text/html; charset=utf-8" {
		t.Fatalf("root: %d %q %v", w.Code, w.Body, w.Header())
	}
	for _, name := range []string{"/missing.html", "/.hidden", "/../index.html", "/nope.js", "/dist/wasm_exec.js"} {
		if w := get(s, http.MethodGet, name, nil); w.Code != http.StatusNotFound {
			t.Errorf("%s: %d, want 404", name, w.Code)
		}
	}
	if w := get(s, http.MethodGet, "/"+GhosttyStub, nil); w.Code != http.StatusOK {
		t.Fatalf("ghostty stub: %d", w.Code)
	}
	if w := get(s, http.MethodGet, "/icon-512.png", nil); w.Code != http.StatusOK || w.Header().Get("Content-Type") != "image/png" {
		t.Fatalf("icon: %d %v", w.Code, w.Header())
	}
}

func TestPageGzipNegotiation(t *testing.T) {
	s := testSite(t, true)
	plain := "\x00asm wasm bytes"
	for _, tc := range []struct {
		accept string
		gzip   bool
	}{
		{"gzip, deflate, br", true},
		{"br;q=1.0, GZIP;q=0.5", true},
		{"*", true},
		{"", false},
		{"gzip;q=0", false},
		{"gzip;q=0.0", false},
		{"gzip;q=0, *", false},
		{"*;q=0", false},
		{"deflate", false},
	} {
		w := get(s, http.MethodGet, "/crude.wasm", http.Header{"Accept-Encoding": {tc.accept}})
		if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "application/wasm" {
			t.Fatalf("%q: %d %v", tc.accept, w.Code, w.Header())
		}
		body := w.Body.Bytes()
		if tc.gzip {
			if w.Header().Get("Content-Encoding") != "gzip" || !strings.HasSuffix(w.Header().Get("ETag"), `-gzip"`) {
				t.Fatalf("%q: headers %v", tc.accept, w.Header())
			}
			zr, err := gzip.NewReader(bytes.NewReader(body))
			if err != nil {
				t.Fatalf("%q: %v", tc.accept, err)
			}
			body, _ = io.ReadAll(zr)
		} else if w.Header().Get("Content-Encoding") != "" || strings.HasSuffix(w.Header().Get("ETag"), `-gzip"`) {
			t.Fatalf("%q: headers %v", tc.accept, w.Header())
		}
		if string(body) != plain {
			t.Fatalf("%q: body %q", tc.accept, body)
		}
	}
}

func TestPageValidatorsAndMethods(t *testing.T) {
	s := testSite(t, true)
	first := get(s, http.MethodGet, "/crude.js", nil)
	etag := first.Header().Get("ETag")
	if etag == "" || first.Header().Get("Cache-Control") != "no-cache" || first.Header().Get("Content-Length") != "9" {
		t.Fatalf("headers %v", first.Header())
	}
	for _, header := range []string{etag, "W/" + etag, `"other", ` + etag, "*"} {
		if w := get(s, http.MethodGet, "/crude.js", http.Header{"If-None-Match": {header}}); w.Code != http.StatusNotModified || w.Body.Len() != 0 {
			t.Errorf("If-None-Match %s: %d", header, w.Code)
		}
	}
	if w := get(s, http.MethodGet, "/crude.js", http.Header{"If-None-Match": {`"stale"`}}); w.Code != http.StatusOK {
		t.Fatalf("stale tag: %d", w.Code)
	}
	// A gzip tag does not validate the decoded file.
	gz := get(s, http.MethodGet, "/crude.wasm", http.Header{"Accept-Encoding": {"gzip"}}).Header().Get("ETag")
	if w := get(s, http.MethodGet, "/crude.wasm", http.Header{"If-None-Match": {gz}}); w.Code != http.StatusOK {
		t.Fatalf("gzip tag matched the decoded file: %d", w.Code)
	}
	if w := get(s, http.MethodHead, "/crude.js", nil); w.Code != http.StatusOK || w.Body.Len() != 0 || w.Header().Get("Content-Length") != "9" {
		t.Fatalf("HEAD: %d %d %v", w.Code, w.Body.Len(), w.Header())
	}
	if w := get(s, http.MethodPost, "/crude.js", nil); w.Code != http.StatusMethodNotAllowed || w.Header().Get("Allow") != "GET, HEAD" {
		t.Fatalf("POST: %d %v", w.Code, w.Header())
	}
}

func TestPageSecurityHeaders(t *testing.T) {
	s := testSite(t, true)
	for _, target := range []string{"/", "/nope", "/crude.js"} {
		h := get(s, http.MethodGet, target, nil).Header()
		csp := h.Get("Content-Security-Policy")
		for _, want := range []string{
			"default-src 'none'", "script-src 'self' 'wasm-unsafe-eval'", "frame-ancestors 'none'", "font-src 'self'",
			"connect-src 'self' data: ws://phone.example.ts.net wss://phone.example.ts.net",
		} {
			if !strings.Contains(csp, want) {
				t.Errorf("%s: CSP %q lacks %q", target, csp, want)
			}
		}
		if strings.Contains(csp, "unsafe-inline") {
			t.Errorf("%s: CSP allows inline code: %q", target, csp)
		}
		for key, want := range map[string]string{
			"X-Content-Type-Options": "nosniff", "X-Frame-Options": "DENY", "Referrer-Policy": "no-referrer",
			"Cross-Origin-Opener-Policy": "same-origin",
		} {
			if h.Get(key) != want {
				t.Errorf("%s: %s = %q, want %q", target, key, h.Get(key), want)
			}
		}
	}
	// A Host header that could inject into the policy is left out of it.
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Host = "evil.example; script-src *"
	w := httptest.NewRecorder()
	s.serve(w, r, "/")
	if csp := w.Header().Get("Content-Security-Policy"); strings.Contains(csp, "evil") {
		t.Fatalf("hostile Host reached the policy: %q", csp)
	}
}

// The embedded page itself: every file that index.html loads is one the
// site serves, so a release build that has the bundle has a working page.
func TestEmbeddedPageReferencesExist(t *testing.T) {
	index, ok := embeddedSite().files["index.html"]
	if !ok {
		t.Fatal("index.html is not embedded")
	}
	for _, name := range []string{"crude.js", "input.js", "pairing.js", "crude.css", "manifest.webmanifest", "missing.html", "sw.js", "icon.svg", "icon-512.png"} {
		if _, ok := embeddedSite().files[name]; !ok {
			t.Errorf("%s is not served", name)
		}
	}
	for _, ref := range []string{"crude.js", "crude.css", "manifest.webmanifest"} {
		if !bytes.Contains(index.body, []byte(ref)) {
			t.Errorf("index.html does not load %s", ref)
		}
	}
	if bytes.Contains(index.body, []byte("<script>")) || bytes.Contains(index.body, []byte("style=")) {
		t.Error("index.html has inline script or style, which the policy refuses")
	}
}

// A browser reuses a decoded font for the same URL after a reload, so a new
// font must arrive under a new URL or the page draws its new icons as boxes.
func TestPageStyleNamesFontsByContent(t *testing.T) {
	load := func(font string) string {
		static := fstest.MapFS{
			"index.html":               {Data: []byte("<!doctype html>")},
			"crude.css":                {Data: []byte(`@font-face { src: url("crude-mono-regular.woff2") format("woff2"); }`)},
			"crude-mono-regular.woff2": {Data: []byte(font)},
		}
		s := loadSite(static, fstest.MapFS{}, nil)
		w := get(s, http.MethodGet, "/crude.css", nil)
		if w.Code != http.StatusOK {
			t.Fatalf("crude.css: status %d", w.Code)
		}
		return w.Body.String()
	}
	before, after := load("old glyphs"), load("new glyphs")
	if before == after {
		t.Fatalf("a changed font keeps its URL, so a browser keeps the old one:\n%s", after)
	}
	start := strings.Index(after, `url("`) + len(`url("`)
	ref := after[start : start+strings.Index(after[start:], `"`)]
	if !strings.HasPrefix(ref, "crude-mono-regular.woff2?v=") {
		t.Fatalf("font reference %q does not name the font file with a version", ref)
	}
	static := fstest.MapFS{"crude-mono-regular.woff2": {Data: []byte("new glyphs")}}
	if w := get(loadSite(static, fstest.MapFS{}, nil), http.MethodGet, "/"+ref, nil); w.Code != http.StatusOK || w.Body.String() != "new glyphs" {
		t.Fatalf("versioned font URL %q: status %d body %q", ref, w.Code, w.Body.String())
	}
}

// The page draws Kitty Unicode placeholders with its own copy of the row and
// column diacritics. It must be the table that Crude's renderer writes.
func TestPagePlaceholderDiacriticsMatchRenderer(t *testing.T) {
	source, err := fs.ReadFile(staticFiles, "static/crude.js")
	if err != nil {
		t.Fatal(err)
	}
	text := string(source)
	start := strings.Index(text, "const DIACRITICS = [")
	end := strings.Index(text[max(start, 0):], "];")
	if start < 0 || end < 0 {
		t.Fatal("crude.js has no DIACRITICS table")
	}
	var table []rune
	for field := range strings.SplitSeq(text[start+len("const DIACRITICS = ["):start+end], ",") {
		field = strings.TrimSpace(field)
		if field == "" {
			continue
		}
		v, err := strconv.ParseUint(field, 0, 32)
		if err != nil {
			t.Fatalf("DIACRITICS entry %q: %v", field, err)
		}
		table = append(table, rune(v))
	}
	if len(table) != 297 {
		t.Fatalf("DIACRITICS has %d entries, the Kitty table has 297", len(table))
	}
	for i, r := range table {
		if want := kitty.Diacritic(i); r != want {
			t.Fatalf("DIACRITICS[%d] = %U, renderer uses %U", i, r, want)
		}
	}
}
