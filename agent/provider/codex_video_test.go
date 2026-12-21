package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
)

func TestCodexVideoUploadScope(t *testing.T) {
	for _, mode := range []string{"success", "denied", "cancelled", "other account", "wrong host", "redirect", "uncertain", "missing tool", "proxy"} {
		t.Run(mode, func(t *testing.T) {
			clip := ContentPart{Type: "video", MimeType: "video/mp4", Filename: "private-name.mp4", Data: []byte("\x00\x00\x00\x18ftypisomfixture")}
			p := codexPlanProvider(t, codexBackendURL+"/codex")
			p.AccountID = t.Name()
			if mode == "proxy" {
				p.BaseURL = "https://example.invalid/backend-api/codex"
			}
			var lists, creates, uploads, views atomic.Int32
			rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
				var raw []byte
				if r.Body != nil {
					raw, _ = io.ReadAll(r.Body)
					r.Body.Close()
				}
				reply := func(code int, data string) (*http.Response, error) {
					return &http.Response{StatusCode: code, Request: r, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(data))}, nil
				}
				if r.URL.Host == "test.blob.core.windows.net" {
					uploads.Add(1)
					if r.Method != "PUT" || !bytes.Equal(raw, clip.Data) || r.Header.Get("Authorization") != "" || r.Header.Get("chatgpt-account-id") != "" || r.Header.Get("Cookie") != "" {
						t.Error("upload changed bytes or leaked credentials")
					}
					switch mode {
					case "redirect":
						resp, _ := reply(307, "")
						resp.Header.Set("Location", "https://example.invalid/unauthorized")
						return resp, nil
					case "uncertain":
						return nil, fmt.Errorf("error sending %s", r.URL)
					}
					return reply(201, "")
				}
				if r.URL.Host != "chatgpt.com" || r.Header.Get("Authorization") != "Bearer token-1" || r.Header.Get("chatgpt-account-id") != "acct-1" ||
					bytes.Contains(raw, []byte(clip.Filename)) || bytes.Contains(raw, []byte("secret-signature")) {
					t.Error("incorrect route, account or data disclosure")
				}
				switch r.URL.String() {
				case codexFilesURL:
					creates.Add(1)
					host := "test.blob.core.windows.net"
					if mode == "wrong host" {
						host += ".example.invalid"
					}
					return reply(200, fmt.Sprintf(`{"file_id":"file_test","upload_url":"https://%s/object?sig=secret-signature","upload_headers":{"Authorization":"bad","Cookie":"bad"}}`, host))
				case codexFilesURL + "/file_test/uploaded":
					return reply(200, `{"status":"success"}`)
				case codexAppsURL:
					var rpc struct {
						Method string
						ID     json.RawMessage
					}
					_ = json.Unmarshal(raw, &rpc)
					var result string
					switch rpc.Method {
					case "initialize":
						result = `{"protocolVersion":"2025-06-18","capabilities":{"tools":{}},"serverInfo":{"name":"fixture","version":"1"}}`
					case "tools/list":
						lists.Add(1)
						result = `{"tools":[{"name":"video_understanding.video_view","inputSchema":{"type":"object","properties":{"source_ref":{},"modalities":{},"fps":{}}},"_meta":{"connector_id":"connector_openai_video_tool","_codex_apps":{"resource_uri":"/connector_openai_video_tool/test/video_view"}}}]}`
						if mode == "missing tool" {
							result = `{"tools":[]}`
						}
					case "tools/call":
						views.Add(1)
						if !bytes.Contains(raw, []byte("sediment://file_test")) || !bytes.Contains(raw, []byte(codexView)) {
							t.Error("did not use the exact uploaded reference")
						}
						result = `{"content":[{"type":"text","text":"{\"duration_seconds\":3,\"width\":320,\"height\":180,\"source_fps\":50,\"source_ref\":\"sediment://file_test\"}"}]}`
					default:
						return reply(202, "")
					}
					return reply(200, fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":%s}`, rpc.ID, result))
				}
				t.Error("unexpected destination")
				return reply(404, "")
			})
			client, err := p.Client(WithHTTPClient(&http.Client{Transport: rt}))
			if err != nil {
				t.Fatal(err)
			}
			var app CodexVideo
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			for range 2 {
				got := app.available(ctx, client, "test-model")
				if got != (mode != "proxy" && mode != "missing tool") {
					t.Fatalf("discovery = %v", got)
				}
			}
			if mode == "proxy" && lists.Load() != 0 || mode != "proxy" && lists.Load() != 1 {
				t.Errorf("unexpected discovery count %d", lists.Load())
			}
			asked := 0
			for range 2 {
				parts, err := app.Read(ctx, clip, VideoRequest{VideoID: VideoID(clip.Data), Action: "metadata"}, func(c ContentPart) bool {
					asked++
					if mode == "other account" {
						p.SetOAuth(&OAuthCredentials{AccountID: "different", AccessToken: "another"})
					}
					if mode == "cancelled" {
						cancel()
					}
					return mode != "denied"
				})
				if (err == nil) != (mode == "success") || strings.Contains(fmt.Sprint(err, parts), "secret-signature") || strings.Contains(fmt.Sprint(parts), "file_test") {
					t.Errorf("unexpected result: %v", err)
				}
			}
			wantAsk, wantCreate, wantUpload, wantView := 1, 0, 0, 0
			switch mode {
			case "missing tool", "proxy":
				wantAsk = 0
			case "wrong host":
				wantCreate = 1
			case "redirect", "uncertain":
				wantCreate, wantUpload = 1, 1
			case "success":
				wantCreate, wantUpload, wantView = 1, 1, 2
			}
			if asked != wantAsk || int(creates.Load()) != wantCreate || int(uploads.Load()) != wantUpload || int(views.Load()) != wantView {
				t.Errorf("asked=%d creates=%d uploads=%d views=%d", asked, creates.Load(), uploads.Load(), views.Load())
			}
		})
	}
}
