package mcphost

import (
	"fmt"
	"html"
	"net/http"
	"net/url"
	"strings"
)

// The sign-in pages use the colors of the person's own system and load nothing
// from anywhere, so they look right on a phone and work through any tunnel.
const pageStyle = `
:root{color-scheme:light dark;font:16px/1.5 system-ui,-apple-system,"Segoe UI",Roboto,sans-serif}
*{box-sizing:border-box}
body{margin:0;min-height:100dvh;display:grid;place-items:center;padding:20px;background:Canvas;color:CanvasText}
main{width:100%;max-width:27rem;padding:28px;border:1px solid color-mix(in srgb,CanvasText 18%,Canvas);border-radius:16px}
.mark{font-weight:700;letter-spacing:.02em;color:color-mix(in srgb,CanvasText 62%,Canvas)}
h1{font-size:1.35rem;line-height:1.3;margin:.4rem 0 1rem}
p{margin:0 0 1rem}
.quiet{font-size:.875rem;color:color-mix(in srgb,CanvasText 66%,Canvas)}
.problem{padding:10px 12px;border-radius:10px;border:1px solid color-mix(in srgb,CanvasText 45%,Canvas);font-weight:600}
label{display:block;font-weight:600;margin-bottom:.35rem}
input[type=password]{width:100%;font:inherit;padding:11px 12px;border-radius:10px;border:1px solid color-mix(in srgb,CanvasText 40%,Canvas);background:Field;color:FieldText}
.row{display:flex;flex-wrap:wrap;gap:10px;margin-top:1.4rem}
button,.button{flex:1 1 9rem;min-height:46px;font:inherit;font-weight:600;padding:10px 16px;border-radius:10px;border:1px solid color-mix(in srgb,CanvasText 30%,Canvas);background:Canvas;color:CanvasText;text-align:center;text-decoration:none;cursor:pointer}
.main{background:CanvasText;color:Canvas;border-color:CanvasText}
:focus-visible{outline:3px solid Highlight;outline-offset:2px}
`

func writePage(w http.ResponseWriter, status int, head, title, body string) {
	header := w.Header()
	header.Set("Content-Type", "text/html; charset=utf-8")
	header.Set("Cache-Control", "no-store")
	header.Set("Referrer-Policy", "no-referrer")
	header.Set("X-Content-Type-Options", "nosniff")
	// No form-action: some browsers apply it to the way back to the app too,
	// and the sign-in then stops there.
	header.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'")
	w.WriteHeader(status)
	_, _ = fmt.Fprintf(w, `<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><meta name="robots" content="noindex">%s<title>%s</title><style>%s</style></head><body><main><div class="mark">Crude</div><h1>%s</h1>%s</main></body></html>`,
		head, html.EscapeString(title), pageStyle, html.EscapeString(title), body)
}

// signInPage asks the person to let an app in. needsKey asks for the access key
// too, when the address of the app does not hold it.
func signInPage(w http.ResponseWriter, status int, request signIn, values url.Values, needsKey bool, problem string) {
	app := request.client.Name
	if app == "" {
		app = "An app"
	}
	var out strings.Builder
	if problem != "" {
		fmt.Fprintf(&out, `<p class="problem" role="alert">%s</p>`, html.EscapeString(problem))
	}
	fmt.Fprintf(&out, `<p><strong>%s</strong> asks to drive an agent in your Crude. It can read and change files and run commands in your project, with the approvals that you set in Crude.</p>`, html.EscapeString(app))
	out.WriteString(`<form method="post">`)
	for _, name := range []string{"response_type", "client_id", "redirect_uri", "state", "code_challenge", "code_challenge_method", "resource", "scope"} {
		if value := values.Get(name); value != "" {
			fmt.Fprintf(&out, `<input type="hidden" name="%s" value="%s">`, name, html.EscapeString(value))
		}
	}
	if needsKey {
		out.WriteString(`<label for="key">MCP address or access key</label><input id="key" name="access_key" type="password" autocomplete="off" autofocus required>` +
			`<p class="quiet">Crude showed this address when you made the MCP client account. To get a new one, open the account in Settings &gt; Accounts and turn on New access key.</p>`)
	}
	out.WriteString(`<div class="row"><button class="main" name="answer" value="allow">Allow</button><button name="answer" value="deny" formnovalidate>Cancel</button></div></form>`)
	if target, err := url.Parse(request.redirect); err == nil {
		fmt.Fprintf(&out, `<p class="quiet" style="margin:1.2rem 0 0">Your browser then goes back to %s.</p>`, html.EscapeString(firstText(target.Host, target.Scheme)))
	}
	writePage(w, status, "", "Connect "+firstText(request.client.Name, "this app")+" to Crude", out.String())
}

// signInDone sends the browser back to the app. It is a page and not a
// redirect answer, because a browser can stop a form whose answer goes through
// a second site.
func signInDone(w http.ResponseWriter, address string) {
	safe := html.EscapeString(address)
	writePage(w, http.StatusOK, `<meta http-equiv="refresh" content="0;url=`+safe+`">`, "Back to the app",
		`<p>If the app does not open, use this button.</p><div class="row"><a class="button main" href="`+safe+`">Open the app</a></div>`)
}

func signInProblem(w http.ResponseWriter, status int, text string) {
	writePage(w, status, "", "Crude cannot connect this app", `<p>`+html.EscapeString(text)+`</p>`)
}

// serverPage answers a person who opens the MCP address in a browser.
func serverPage(w http.ResponseWriter) {
	writePage(w, http.StatusOK, "", "Crude's MCP server works", `<p>This address is for apps. Add it in the app that you want to connect, for example as a custom app in Gemini or as a connector in ChatGPT or Claude.</p>`)
}

// wantsPage reports whether a person and not an app sent the request.
func wantsPage(r *http.Request) bool {
	return r.Method == http.MethodGet && strings.Contains(r.Header.Get("Accept"), "text/html")
}
