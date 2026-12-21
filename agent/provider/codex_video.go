package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image/jpeg"
	"image/png"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"crude/internal/retry"
	"crude/types/usertext"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Codex Apps is not the Responses video_read protocol. These are the
// ChatGPT-only endpoints used by openai/codex's codex-mcp and codex-api/files.
// Neither the model nor an OpenAI-compatible proxy supplies these URLs.
const (
	codexBackendURL = "https://chatgpt.com/backend-api"
	codexAppsURL    = codexBackendURL + "/ps/mcp"
	codexFilesURL   = codexBackendURL + "/files"
	codexView       = "video_understanding.video_view"
	videoConnector  = "connector_openai_video_tool"
	videoBodyLimit  = 48 << 20 // base64 frames, audio and the MCP envelope
)

// CodexVideo belongs to one interactive Run. The turn loop serializes all
// reads. Never put upload IDs, grants or catalog data in the transcript.
type CodexVideo struct {
	owner     *Provider
	account   string
	model     string
	resource  string
	transport http.RoundTripper
	files     map[string]string
}

// WithCodexVideo enables discovery, not permission to upload a recording.
func WithCodexVideo(app *CodexVideo) ClientOption {
	return func(c *Client) { c.media.codex = app }
}

func codexClip(p ContentPart) bool {
	return p.Type == ModalityVideo && p.Filename != "mcp-attachment" &&
		(p.MimeType == "video/mp4" || p.MimeType == "video/webm")
}

func (c *Client) directCodexRoute() bool {
	p := c.connection
	return p != nil && c.hc.Transport != nil && p.ProtocolID() == "codex" &&
		p.BaseURL == codexBackendURL+"/codex" && p.authType == AuthChatGPT && p.AccountID != ""
}

// Only an exact, authenticated, first-party route can discover the hosted
// service. Listing the account's tools sends no recording or local path.
func (v *CodexVideo) available(ctx context.Context, c *Client, model string) bool {
	p := c.connection
	if v == nil || !c.directCodexRoute() || model == "" {
		return false
	}
	if v.owner == p && v.model == model {
		return v.resource != ""
	}
	*v = CodexVideo{owner: p, model: model, transport: c.hc.Transport}
	ctx, cancel := context.WithTimeout(ctx, listingRequestTimeout)
	defer cancel()
	auth, err := p.resolveAuth(ctx)
	if err != nil || auth.OAuth == nil || auth.OAuth.AccountID == "" || auth.OAuth.AccessToken == "" {
		return false
	}
	v.account = auth.OAuth.AccountID
	session, err := v.connect(ctx)
	if err != nil {
		return false
	}
	defer session.Close()
	for tool, err := range session.Tools(ctx, nil) {
		if err != nil {
			return false
		}
		if tool.Name != codexView || tool.Meta["connector_id"] != videoConnector {
			continue
		}
		schema, _ := tool.InputSchema.(map[string]any)
		props, _ := schema["properties"].(map[string]any)
		if props["source_ref"] == nil || props["modalities"] == nil || props["fps"] == nil {
			continue
		}
		meta, _ := tool.Meta["_codex_apps"].(map[string]any)
		uri, _ := meta["resource_uri"].(string)
		if !strings.HasPrefix(uri, "/"+videoConnector+"/") || !strings.HasSuffix(uri, "/video_view") {
			continue
		}
		v.resource, v.files = uri, make(map[string]string)
		return true
	}
	return false
}

// Resolve the same account again after a human decision and on each backend
// request. Signed storage PUTs use a separate client without this transport.
type videoTransport struct {
	app *CodexVideo
	ctx context.Context
}

func (t videoTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	v := t.app
	if err := t.ctx.Err(); err != nil {
		return nil, err
	}
	if req.URL.Scheme != "https" || req.URL.Host != "chatgpt.com" || req.URL.User != nil ||
		v.owner.BaseURL != codexBackendURL+"/codex" || v.owner.ProtocolID() != "codex" {
		return nil, errors.New("the Codex video connection changed")
	}
	auth, err := v.owner.resolveAuth(t.ctx)
	if err != nil || auth.OAuth == nil || auth.OAuth.AccountID != v.account || auth.OAuth.AccessToken == "" {
		return nil, errors.New("the Codex video sign-in changed")
	}
	request := req.Clone(t.ctx)
	request.Header.Set("Authorization", "Bearer "+auth.OAuth.AccessToken)
	request.Header.Set("ChatGPT-Account-ID", v.account)
	request.Header.Set("X-OpenAI-Product-Sku", "codex")
	request.Header.Set("originator", openAIOAuthOrigin)
	request.Header.Set("version", codexClientVersion)
	request.Header.Set("User-Agent", "crude/"+codexClientVersion)
	resp, err := v.transport.RoundTrip(request)
	if err == nil {
		resp.Body = http.MaxBytesReader(nil, resp.Body, videoBodyLimit)
	}
	return resp, err
}

func videoHTTP(transport http.RoundTripper) *http.Client {
	return &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
}

func (v *CodexVideo) connect(ctx context.Context) (*mcp.ClientSession, error) {
	client := mcp.NewClient(&mcp.Implementation{Name: "crude", Version: codexClientVersion}, &mcp.ClientOptions{
		Capabilities: &mcp.ClientCapabilities{}, MultiRoundTrip: &mcp.MultiRoundTripOptions{Disabled: true},
	})
	return client.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint: codexAppsURL, HTTPClient: videoHTTP(videoTransport{v, ctx}),
		DisableStandaloneSSE: true, MaxRetries: -1, MaxEventSize: videoBodyLimit,
	}, &mcp.ClientSessionOptions{ProtocolVersion: "2025-06-18"})
}

var codexFileID = regexp.MustCompile(`^file[_-][a-zA-Z0-9_-]+$`)

func (v *CodexVideo) postFile(ctx context.Context, path string, body any, dst any) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, codexFilesURL+path, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := videoHTTP(videoTransport{v, ctx}).Do(req)
	if err != nil {
		return usertext.InputError("Could not reach Codex file storage. Check the connection.")
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return usertext.InputError(fmt.Sprintf("Codex file storage returned HTTP %d. Use local video reads.", resp.StatusCode))
	}
	data, err := readBounded(resp.Body, 1<<20)
	if err != nil || json.Unmarshal(data, dst) != nil {
		return usertext.InputError("Could not read the Codex file storage reply.")
	}
	return nil
}

func (v *CodexVideo) upload(ctx context.Context, clip ContentPart) (string, error) {
	name := "recording." + strings.TrimPrefix(clip.MimeType, "video/")
	create := map[string]any{"file_name": name, "file_size": len(clip.Data), "use_case": "codex",
		"codex_connector_id": videoConnector, "codex_action_name": "video_view", "codex_model": v.model}
	var file struct {
		ID      string            `json:"file_id"`
		URL     string            `json:"upload_url"`
		Headers map[string]string `json:"upload_headers"`
		Reserve bool              `json:"pdf_c2pa_reservation"`
	}
	if err := v.postFile(ctx, "", create, &file); err != nil {
		return "", err
	}
	u, err := url.Parse(file.URL)
	if err != nil || !codexFileID.MatchString(file.ID) || u.Scheme != "https" || u.User != nil || u.Fragment != "" ||
		(u.Port() != "" && u.Port() != "443") || (!strings.HasSuffix(u.Hostname(), ".blob.core.windows.net") && !strings.HasSuffix(u.Hostname(), ".oaiusercontent.com")) {
		return "", usertext.InputError("Codex returned an invalid upload destination. No video was sent.")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, file.URL, bytes.NewReader(clip.Data))
	if err != nil {
		return "", usertext.InputError("Invalid video upload address.")
	}
	req.Header.Set("Content-Type", clip.MimeType)
	req.Header.Set("x-ms-blob-type", "BlockBlob")
	req.Header.Set("x-ms-client-request-id", newSessionUUID())
	for key, value := range file.Headers {
		switch strings.ToLower(key) {
		case "x-ms-blob-type", "x-ms-version", "x-ms-blob-content-type", "content-type":
			req.Header.Set(key, value)
		}
	}
	// A reconnect during file creation must not send bytes to the old account.
	if auth := v.owner.OAuth(); ctx.Err() != nil || auth == nil || auth.AccountID != v.account {
		return "", usertext.InputError("The Codex upload stopped. No video was sent.")
	}
	resp, err := videoHTTP(v.transport).Do(req)
	if err != nil {
		// The error can contain a signed URL. Do not retry an uncertain PUT.
		return "", usertext.InputError("Could not confirm the upload to OpenAI. Crude will not resend this video.")
	}
	resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return "", usertext.InputError(fmt.Sprintf("Video upload returned HTTP %d. Use local video reads.", resp.StatusCode))
	}
	finalize := map[string]any{}
	if file.Reserve {
		finalize["pdf_c2pa_create_request"] = create
	}
	for {
		var done struct{ Status string }
		if err := v.postFile(ctx, "/"+file.ID+"/uploaded", finalize, &done); err != nil {
			return "", err
		}
		switch done.Status {
		case "success":
			return "sediment://" + file.ID, nil
		case "retry":
			if err := retry.Wait(ctx, 250*time.Millisecond); err != nil {
				return "", err
			}
		default:
			return "", usertext.InputError("OpenAI did not confirm the uploaded video. Use local video reads.")
		}
	}
}

// Read sends only the selected immutable clip, once per turn after a human
// choice. Only server-issued file pointers can reach the hosted tool.
func (v *CodexVideo) Read(ctx context.Context, clip ContentPart, r VideoRequest, approve func(ContentPart) bool) ([]ContentPart, error) {
	if v == nil || v.resource == "" || !codexClip(clip) || VideoID(clip.Data) != r.VideoID || MediaMIME(clip.Data) != clip.MimeType {
		return nil, usertext.InputError("Codex Video Understanding is unavailable for this recording. Use local video reads.")
	}
	args := map[string]any{"modalities": []string{}}
	if r.Action == "read" {
		if r.Start < 0 || r.End <= r.Start || r.End-r.Start > 120 || r.Frames.Crop != nil || len(r.Modalities) == 0 ||
			slices.ContainsFunc(r.Modalities, func(m string) bool { return m != "frames" && m != "audio" }) {
			return nil, usertext.InputError("Request up to 120 seconds of frames or audio. Cropping requires local video reads.")
		}
		args["start"], args["end"], args["modalities"] = r.Start, r.End, r.Modalities
		if slices.Contains(r.Modalities, "frames") {
			fps := r.Frames.FPS
			n := r.FrameCount(r.End)
			if fps < 0.01 || fps > 60 || !(n >= 1 && n <= 120) {
				return nil, usertext.InputError("Request 1 to 120 frames at up to 60 fps.")
			}
			args["fps"] = fps
			if size := r.Frames.Size; size != nil {
				if size.Width < 16 || size.Height < 16 || size.Width > 2048 || size.Height > 2048 || size.Width*size.Height*int(n) > 24<<20 {
					return nil, usertext.InputError("Request fewer or smaller frames from Codex.")
				}
				args["resolution"] = map[string]int{"width": size.Width, "height": size.Height}
			}
		}
	} else if r.Action != "metadata" {
		return nil, usertext.InputError("Choose metadata or read.")
	}
	ref, attempted := v.files[r.VideoID]
	if !attempted {
		v.files[r.VideoID] = ""
		if ctx.Err() != nil || approve == nil || !approve(clip) {
			return nil, usertext.InputError("Upload not approved. Use local video reads.")
		}
		if VideoID(clip.Data) != r.VideoID {
			return nil, usertext.InputError("The video changed before upload. Read it again.")
		}
	} else if ref == "" {
		return nil, usertext.InputError("This video upload was declined or failed. Use local video reads.")
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	if ref == "" {
		var err error
		ref, err = v.upload(ctx, clip)
		if err != nil {
			return nil, err
		}
		v.files[r.VideoID] = ref
	}
	args["source_ref"] = ref
	session, err := v.connect(ctx)
	if err != nil {
		return nil, usertext.InputError("Could not reach Codex Video Understanding. Use local video reads.")
	}
	defer session.Close()
	result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: codexView, Arguments: args, Meta: mcp.Meta{
		"_codex_apps": map[string]any{"resource_uri": v.resource, "contains_mcp_source": true, "call_id": "call_" + newSessionUUID()},
	}})
	if err != nil || result == nil || result.IsError || len(result.Content) == 0 {
		return nil, usertext.InputError("Codex could not read this interval. Try a shorter interval or use local video reads.")
	}
	return codexVideoParts(result.Content, r)
}

// Do not forward arbitrary tool text, remote references, URLs or cursors.
func codexVideoParts(content []mcp.Content, r VideoRequest) ([]ContentPart, error) {
	var info struct {
		Duration float64 `json:"duration_seconds"`
		Width    int     `json:"width"`
		Height   int     `json:"height"`
		FPS      float64 `json:"source_fps"`
		Audio    bool    `json:"has_audio"`
		Count    int     `json:"frame_count"`
		Next     *string `json:"next_cursor,omitempty"`
	}
	first, ok := content[0].(*mcp.TextContent)
	if !ok || json.Unmarshal([]byte(first.Text), &info) != nil || info.Duration <= 0 || info.Width <= 0 || info.Height <= 0 || info.Next != nil {
		return nil, usertext.InputError("Codex returned incomplete video data. Request a shorter interval.")
	}
	raw, _ := json.Marshal(info)
	parts := []ContentPart{{Type: "text", Text: string(raw)}}
	frames, sounds, total, pixels := 0, 0, 0, 0
	for _, block := range content[1:] {
		switch b := block.(type) {
		case *mcp.ImageContent:
			total += len(b.Data)
			if r.Action != "read" || !slices.Contains(r.Modalities, "frames") || frames >= 120 || total > 24<<20 || ValidateImageBytes(b.MIMEType, b.Data) != nil {
				return nil, usertext.InputError("Codex returned unexpected frames. Request fewer or smaller frames.")
			}
			decode := png.DecodeConfig
			if b.MIMEType == "image/jpeg" {
				decode = jpeg.DecodeConfig
			}
			cfg, err := decode(bytes.NewReader(b.Data))
			if err != nil || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > 2048 || cfg.Height > 2048 || pixels+cfg.Width*cfg.Height > 24<<20 {
				return nil, usertext.InputError("Codex returned invalid or oversized frames. Request fewer or smaller frames.")
			}
			pixels += cfg.Width * cfg.Height
			parts = append(parts, ContentPart{Type: "image_url", MimeType: b.MIMEType, Data: b.Data})
			frames++
		case *mcp.AudioContent:
			if r.Action != "read" || !slices.Contains(r.Modalities, "audio") || sounds != 0 || b.MIMEType != "audio/wav" || MediaMIME(b.Data) != b.MIMEType {
				return nil, usertext.InputError("Codex returned invalid video audio.")
			}
			parts = append(parts, ContentPart{Type: "audio", MimeType: b.MIMEType, Data: b.Data})
			sounds++
		}
	}
	if frames != info.Count || r.Action == "read" && (frames+sounds == 0 ||
		slices.Contains(r.Modalities, "frames") && float64(frames) != r.FrameCount(min(r.End, info.Duration)) ||
		slices.Contains(r.Modalities, "audio") && sounds == 0) {
		return nil, usertext.InputError("Codex did not return the requested media. Try another interval.")
	}
	return parts, nil
}
