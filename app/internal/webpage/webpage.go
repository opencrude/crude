// Package webpage serves Crude's browser client: the page, its script and
// style, the terminal bundle (ghostty-web) and the WebAssembly client that
// go run ./tools/webbuild writes into dist/. Everything is embedded in the
// crude binary, so the core's web endpoint needs no files at run time.
//
// The page is strict about where it loads from: one origin, no inline script
// or style, no frames. The WebSocket that carries the terminal is end-to-end
// encrypted by the client, so the page trusts no proxy between the browser
// and the core.
package webpage

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"io"
	"io/fs"
	"net/http"
	"path"
	"regexp"
	"strconv"
	"strings"

	"crude/assets"
)

//go:embed static
var staticFiles embed.FS

// dist holds the generated bundle. A checkout holds only .gitkeep there
// until tools/webbuild runs; the page then explains that this build has no
// browser client.
//
//go:embed all:dist
var distFiles embed.FS

// asset is one file the page may load.
type asset struct {
	body        []byte
	gzipped     bool // body is gzip data; the name has no .gz
	contentType string
	etag        string
}

// bundleFiles are the files tools/webbuild writes. The page works only when
// all of them are present.
var bundleFiles = []string{"crude.wasm", "wasm_exec.js", "ghostty-web.js", GhosttyStub}

// GhosttyStub is the empty module that ghostty-web imports before it loads
// its WebAssembly; tools/webbuild copies it next to the bundle.
const GhosttyStub = "__vite-browser-external-2447137e.js"

var site = loadSite(mustSub(staticFiles, "static"), mustSub(distFiles, "dist"))

func mustSub(fsys fs.FS, dir string) fs.FS {
	sub, err := fs.Sub(fsys, dir)
	if err != nil {
		panic(err) // embedded directories always exist
	}
	return sub
}

type siteFiles struct {
	files    map[string]asset
	complete bool
}

var contentTypes = map[string]string{
	".html": "text/html; charset=utf-8", ".css": "text/css; charset=utf-8",
	".js": "text/javascript; charset=utf-8", ".wasm": "application/wasm",
	".svg": "image/svg+xml", ".png": "image/png", ".webmanifest": "application/manifest+json",
	".woff2": "font/woff2",
}

// loadSite collects the page files: static holds the hand-written page and
// dist the generated bundle, where a .gz file is served under its name
// without the suffix.
func loadSite(static, dist fs.FS) siteFiles {
	s := siteFiles{files: map[string]asset{}}
	add := func(name string, body []byte, gzipped bool) {
		sum := sha256.Sum256(body)
		s.files[name] = asset{body: body, gzipped: gzipped, contentType: contentTypes[path.Ext(name)], etag: hex.EncodeToString(sum[:12])}
	}
	walk := func(fsys fs.FS, generated bool) {
		_ = fs.WalkDir(fsys, ".", func(name string, entry fs.DirEntry, err error) error {
			if err != nil || entry.IsDir() || strings.HasPrefix(path.Base(name), ".") {
				return err
			}
			body, err := fs.ReadFile(fsys, name)
			if err != nil {
				return err
			}
			gzipped := false
			if generated {
				name, gzipped = strings.CutSuffix(name, ".gz")
			}
			add(name, body, gzipped)
			return nil
		})
	}
	walk(static, false)
	walk(dist, true)
	add("icon.svg", assets.IconSVG, false)
	add("icon-512.png", assets.IconPNG, false)
	// A browser keeps the font it decoded for a URL across reloads, even
	// after the file at that URL changes, and then draws icons the new
	// build uses as empty boxes. The style sheet names each font with its
	// content tag, so the font of a new build has a new URL.
	if css, ok := s.files["crude.css"]; ok && !css.gzipped {
		body := css.body
		for name, file := range s.files {
			if path.Ext(name) == ".woff2" {
				body = bytes.ReplaceAll(body, []byte(`url("`+name+`")`), []byte(`url("`+name+`?v=`+file.etag+`")`))
			}
		}
		add("crude.css", body, false)
	}
	s.complete = true
	for _, name := range bundleFiles {
		if _, ok := s.files[name]; !ok {
			s.complete = false
		}
	}
	return s
}

// Complete reports whether this build embeds the browser client.
func Complete() bool { return site.complete }

// hostPattern accepts the Host header forms a browser sends: a name, an IPv4
// address or a bracketed IPv6 address, with an optional port.
var hostPattern = regexp.MustCompile(`^(\[[0-9A-Fa-f:.]+\]|[A-Za-z0-9.-]+)(:[0-9]{1,5})?$`)

// securityHeaders sets the headers every response carries.
func securityHeaders(w http.ResponseWriter, r *http.Request) {
	connect := "'self' data:"
	if hostPattern.MatchString(r.Host) {
		// 'self' does not cover WebSocket schemes in every browser. A proxy
		// may end TLS, so allow both schemes on this host only.
		connect += " ws://" + r.Host + " wss://" + r.Host
	}
	h := w.Header()
	h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self' 'wasm-unsafe-eval'; style-src 'self'; "+
		"img-src 'self' data: blob:; font-src 'self'; connect-src "+connect+"; manifest-src 'self'; worker-src 'self'; "+
		"base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cross-Origin-Opener-Policy", "same-origin")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), payment=(), usb=()")
}

// Serve answers one request for a page file. name is the request path
// below the endpoint's public path, starting with a slash.
func Serve(w http.ResponseWriter, r *http.Request, name string) { site.serve(w, r, name) }

func (s siteFiles) serve(w http.ResponseWriter, r *http.Request, name string) {
	securityHeaders(w, r)
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	name = strings.TrimPrefix(name, "/")
	if name == "" {
		name = "index.html"
		if !s.complete {
			name = "missing.html"
		}
	}
	file, ok := s.files[name]
	if !ok || name == "missing.html" && s.complete {
		http.NotFound(w, r)
		return
	}
	// A gzip file goes out as is to a browser that takes gzip, else
	// decoded. The two are different representations, with their own tags.
	sendGzip := file.gzipped && acceptsGzip(r)
	etag := `"` + file.etag + `"`
	if sendGzip {
		etag = `"` + file.etag + `-gzip"`
	}
	h := w.Header()
	h.Set("Content-Type", file.contentType)
	// The page and its client must come from the same build: check every
	// time, and let the ETag make that cheap.
	h.Set("Cache-Control", "no-cache")
	h.Set("ETag", etag)
	h.Add("Vary", "Accept-Encoding")
	if matchesETag(r.Header.Get("If-None-Match"), etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	status := http.StatusOK
	if name == "missing.html" {
		status = http.StatusServiceUnavailable
	}
	body := io.Reader(bytes.NewReader(file.body))
	switch {
	case sendGzip:
		h.Set("Content-Encoding", "gzip")
		h.Set("Content-Length", strconv.Itoa(len(file.body)))
	case file.gzipped:
		zr, err := gzip.NewReader(body)
		if err != nil {
			http.Error(w, "broken page file", http.StatusInternalServerError)
			return
		}
		defer zr.Close()
		body = zr
	default:
		h.Set("Content-Length", strconv.Itoa(len(file.body)))
	}
	w.WriteHeader(status)
	if r.Method == http.MethodHead {
		return
	}
	_, _ = io.Copy(w, body)
}

// matchesETag reports whether an If-None-Match header names etag. Weak
// comparison applies, as RFC 9110 asks for If-None-Match.
func matchesETag(header, etag string) bool {
	for candidate := range strings.SplitSeq(header, ",") {
		candidate = strings.TrimPrefix(strings.TrimSpace(candidate), "W/")
		if candidate == "*" || candidate == etag {
			return true
		}
	}
	return false
}

// acceptsGzip reports whether the request's Accept-Encoding takes gzip with
// a weight above zero. A gzip entry wins over a "*" entry.
func acceptsGzip(r *http.Request) bool {
	gzipWeight, starWeight := -1.0, -1.0
	for part := range strings.SplitSeq(r.Header.Get("Accept-Encoding"), ",") {
		coding, params, _ := strings.Cut(strings.TrimSpace(part), ";")
		coding = strings.TrimSpace(coding)
		weight := 1.0
		for param := range strings.SplitSeq(params, ";") {
			key, value, _ := strings.Cut(strings.TrimSpace(param), "=")
			if strings.EqualFold(strings.TrimSpace(key), "q") {
				q, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
				if err != nil {
					q = 0
				}
				weight = q
			}
		}
		switch {
		case strings.EqualFold(coding, "gzip"):
			gzipWeight = weight
		case coding == "*":
			starWeight = weight
		}
	}
	if gzipWeight >= 0 {
		return gzipWeight > 0
	}
	return starWeight > 0
}
