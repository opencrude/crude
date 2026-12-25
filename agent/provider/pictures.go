package provider

import (
	"bytes"
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"hash/maphash"
	"net/http"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"

	"crude/agent/prompt"
	"crude/internal/logger"

	"golang.org/x/sync/errgroup"
)

// A conversation resends every picture on every turn. One picture over a
// provider limit therefore fails not one request but each later one. Crude
// fits the pictures of the outgoing request to the published limits, learns a
// lower limit that a provider states, and leaves out a picture the provider
// cannot read. The canonical conversation keeps the original bytes.

const (
	learnedPictureEdge  LearnedLimit = "picture_edge"
	learnedPictureBytes LearnedLimit = "picture_bytes"
	learnedPictureCount LearnedLimit = "picture_count"
	refusedPicture      LearnedLimit = "picture_refused:" // followed by the picture ID
)

// sentPictures is one message's content after fitting.
type sentPictures struct {
	content MessageContent // empty when the original content fits
	ids     []string       // one per picture, of the payload as sent
}

func (s sentPictures) size() int { return len(s.content) + 256 }

type pictureKey struct {
	hash   uint64
	length int
	limits pictureLimits
}

type fittedPictures struct {
	key   pictureKey
	value sentPictures
}

// pictureCache keeps the fitted form of recent messages. Without it every
// request of a conversation would decode and resize the same screenshots.
type pictureCache struct {
	mu      sync.Mutex
	seed    maphash.Seed
	entries map[pictureKey]*list.Element
	recent  list.List
	size    int
}

const pictureCacheSize = 128 << 20

var fittedPictureCache = pictureCache{seed: maphash.MakeSeed(), entries: make(map[pictureKey]*list.Element)}

func (c *pictureCache) get(key pictureKey) (sentPictures, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	item := c.entries[key]
	if item == nil {
		return sentPictures{}, false
	}
	c.recent.MoveToFront(item)
	return item.Value.(fittedPictures).value, true
}

func (c *pictureCache) put(key pictureKey, value sentPictures) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries[key] != nil {
		return
	}
	c.entries[key] = c.recent.PushFront(fittedPictures{key, value})
	c.size += value.size()
	for c.size > pictureCacheSize && c.recent.Len() > 1 {
		old := c.recent.Remove(c.recent.Back()).(fittedPictures)
		delete(c.entries, old.key)
		c.size -= old.value.size()
	}
}

// pictureID names a picture by the exact text that carries it on the wire.
func pictureID(payload string) string {
	if strings.HasPrefix(payload, "data:") {
		_, payload, _ = strings.Cut(payload, ",")
	}
	sum := sha256.Sum256([]byte(payload))
	return hex.EncodeToString(sum[:12])
}

func omittedPicture(note string) ContentPart { return ContentPart{Type: "text", Text: note} }

func fitContent(ctx context.Context, content MessageContent, limits pictureLimits) (sentPictures, error) {
	limits.Count = 0 // The count is a property of the request, not of a picture.
	key := pictureKey{maphash.String(fittedPictureCache.seed, string(content)), len(content), limits}
	if value, ok := fittedPictureCache.get(key); ok {
		return value, nil
	}
	var value sentPictures
	var parts []ContentPart
	changed := false
	for _, part := range content.Parts() {
		if part.Type != "image_url" || part.ImageURL == nil && len(part.Data) == 0 {
			parts = append(parts, part)
			continue
		}
		data, payload := part.Data, ""
		if len(data) == 0 {
			payload = part.ImageURL.URL
			if _, encoded, ok := strings.Cut(payload, ";base64,"); ok && strings.HasPrefix(payload, "data:") {
				data, _ = base64.StdEncoding.DecodeString(encoded)
			}
		}
		// Without bytes the provider fetches the address, or refuses it.
		var fitted []fittedPicture
		if len(data) > 0 {
			var err error
			fitted, err = fitPicture(ctx, data, limits)
			if ctx.Err() != nil {
				return sentPictures{}, ctx.Err()
			}
			if err != nil {
				note := prompt.PictureUnreadable
				if errors.Is(err, errPictureTooLarge) {
					note = prompt.PictureTooLarge
				}
				parts, changed = append(parts, omittedPicture(note)), true
				logIf(func(l *logger.Logger) {
					l.Warn("PROVIDER", "picture_left_out", "bytes", len(data), "error", err.Error())
				})
				continue
			}
		}
		if len(fitted) == 0 {
			if payload == "" {
				payload = base64.StdEncoding.EncodeToString(data)
			}
			value.ids = append(value.ids, pictureID(payload))
			parts = append(parts, part)
			continue
		}
		changed = true
		for i, picture := range fitted {
			if len(fitted) > 1 {
				parts = append(parts, ContentPart{Type: "text", Text: prompt.PictureSection(i+1, len(fitted))})
			}
			next := part
			next.MimeType = picture.mime
			encoded := base64.StdEncoding.EncodeToString(picture.data)
			if len(part.Data) > 0 {
				next.Data = picture.data
			} else {
				next.ImageURL = &ImageURL{URL: "data:" + picture.mime + ";base64," + encoded, Detail: part.ImageURL.Detail}
			}
			value.ids = append(value.ids, pictureID(encoded))
			parts = append(parts, next)
		}
	}
	if changed {
		value.content = PartsContent(parts)
	}
	fittedPictureCache.put(key, value)
	return value, nil
}

// pictureLimits joins what the provider publishes with what this connection
// stated and what the current request already learned.
func (c *Client) pictureLimits(req *ChatRequest) pictureLimits {
	limits := documentedPictureLimits(c.proto.Info().ID, req.Model).tightened(req.projection.pictures)
	key := c.featureKey(req.Model)
	if key.scope == "" {
		return limits
	}
	learned := func(kind LearnedLimit) int {
		key.kind = kind
		return activeLearnedLimits().get(key)
	}
	return limits.tightened(pictureLimits{Edge: learned(learnedPictureEdge), Bytes: learned(learnedPictureBytes), Count: learned(learnedPictureCount)})
}

// fitPictures returns the messages with pictures that this connection accepts.
// The result is the input slice when nothing changes.
func (c *Client) fitPictures(ctx context.Context, req *ChatRequest, messages []ChatMessage) []ChatMessage {
	var at []int
	for i, m := range messages {
		if !m.Content.IsText() && strings.Contains(string(m.Content), `"image_url"`) {
			at = append(at, i)
		}
	}
	if len(at) == 0 {
		return messages
	}
	limits := c.pictureLimits(req)
	sent := make([]sentPictures, len(at))
	work, workCtx := errgroup.WithContext(ctx)
	work.SetLimit(max(1, min(4, runtime.GOMAXPROCS(0)/2)))
	for n, i := range at {
		work.Go(func() (err error) {
			sent[n], err = fitContent(workCtx, messages[i].Content, limits)
			return err
		})
	}
	if work.Wait() != nil {
		return messages // The turn was cancelled; the request reports it.
	}
	key := c.featureKey(req.Model)
	refused := func(id string) bool {
		key.kind = refusedPicture + LearnedLimit(id)
		return slices.Contains(req.projection.refused, id) || key.scope != "" && activeLearnedLimits().get(key) != 0
	}
	total := 0
	for _, s := range sent {
		for _, id := range s.ids {
			if !refused(id) {
				total++
			}
		}
	}
	// Leave out the oldest pictures in steps, so the prefix of a long
	// conversation does not change on each turn.
	drop := 0
	if limits.Count > 0 && total > limits.Count {
		step := max(1, limits.Count/5)
		drop = (total - limits.Count + step - 1) / step * step
	}
	out := messages
	for n, i := range at {
		content := messages[i].Content
		if sent[n].content != "" {
			content = sent[n].content
		}
		if drop > 0 || slices.ContainsFunc(sent[n].ids, refused) {
			parts := content.Parts()
			picture := 0
			for j, part := range parts {
				if part.Type != "image_url" || part.ImageURL == nil && len(part.Data) == 0 {
					continue
				}
				id := sent[n].ids[picture]
				picture++
				if refused(id) {
					parts[j] = omittedPicture(prompt.PictureUnreadable)
				} else if drop > 0 {
					drop--
					parts[j] = omittedPicture(prompt.PictureOverCount)
				}
			}
			content = PartsContent(parts)
		}
		if content == messages[i].Content {
			continue
		}
		if &out[0] == &messages[0] {
			out = slices.Clone(messages)
		}
		out[i].Content = content
	}
	return out
}

var (
	// Anthropic: "At least one of the image dimensions exceed max allowed size
	// for many-image requests: 3000 pixels", "… exceed max allowed size: 8000 pixels".
	statedPictureEdge = regexp.MustCompile(`image dimensions exceed max allowed size[^:]*:\s*(\d+)\s*pixels`)
	// Anthropic and Bedrock: "image exceeds 5 MB maximum: 6000000 bytes > 5242880 bytes".
	statedPictureBytes = regexp.MustCompile(`image exceeds [\d.]+ ?mb maximum: \d+ bytes > (\d+) bytes`)
	// Anthropic: "too many images and documents: 101 + 0 > 100".
	statedPictureCount = regexp.MustCompile(`too many images[^:]*:[\d\s+]*> (\d+)`)
	// The wire position of the rejected value, in either common notation.
	rejectedPath = regexp.MustCompile(`\b(?:messages|input|contents)(?:\.\w+|\[\w+\])+`)
	pathStep     = regexp.MustCompile(`\w+`)
	// Refusals that name a bad picture but not which one.
	unreadablePicture = regexp.MustCompile(`could not process image|unable to process (?:input )?image|you uploaded an unsupported image|image_parse_error|invalid_image_format|invalid image data`)
)

// statedPictureLimit reads a limit that the provider stated in its refusal.
func statedPictureLimit(text string) (kind LearnedLimit, value int) {
	for _, stated := range []struct {
		pattern *regexp.Regexp
		kind    LearnedLimit
	}{{statedPictureEdge, learnedPictureEdge}, {statedPictureBytes, learnedPictureBytes}, {statedPictureCount, learnedPictureCount}} {
		if match := stated.pattern.FindStringSubmatch(text); match != nil {
			if n, err := strconv.Atoi(match[1]); err == nil && n > 0 {
				return stated.kind, n
			}
		}
	}
	return "", 0
}

// adaptPictures changes only the pictures that a refusal is about: first to a
// limit it states, then by leaving out the one it names.
func (c *Client) adaptPictures(ctx context.Context, req *ChatRequest, body []byte, cause error) (next ChatRequest, replacement []byte, kind LearnedLimit, value int) {
	status, text, param, ok := rejectionText(cause)
	if !ok || !slices.Contains([]int{0, http.StatusBadRequest, http.StatusRequestEntityTooLarge, http.StatusUnprocessableEntity}, status) ||
		!hasInputPart(req.Messages, "image_url") {
		return next, nil, "", 0
	}
	try := func(change func(*requestProjection)) bool {
		next = *req
		change(&next.projection)
		next = *c.projectFeatures(ctx, &next, "")
		encoded, err := c.encodeChatRequest(&next)
		if err != nil || ctx.Err() != nil || bytes.Equal(encoded, body) {
			return false
		}
		replacement = encoded
		return true
	}
	if kind, value = statedPictureLimit(text); kind != "" {
		var stated pictureLimits
		switch kind {
		case learnedPictureEdge:
			stated.Edge = value
		case learnedPictureBytes:
			stated.Bytes = value
		case learnedPictureCount:
			stated.Count = value
		}
		if try(func(p *requestProjection) { p.pictures = p.pictures.tightened(stated) }) {
			return next, replacement, kind, value
		}
	}
	// A stored response can lose its pictures on the provider's side. That
	// recovery sends the whole conversation again and owns this refusal.
	if PlanResponseContinuation(req).PreviousResponseID != "" {
		return next, nil, "", 0
	}
	id := namedPicture(body, strings.ToLower(param)+" "+text)
	if id == "" && unreadablePicture.MatchString(text) {
		id = newestPicture(req.Messages)
	}
	if id == "" || !try(func(p *requestProjection) { p.refused = append(slices.Clone(p.refused), id) }) {
		return next, nil, "", 0
	}
	return next, replacement, refusedPicture + LearnedLimit(id), 1
}

// newestPicture is the best suspect of a refusal without a position: the
// provider accepted the earlier ones.
func newestPicture(messages []ChatMessage) string {
	for _, m := range slices.Backward(messages) {
		if m.Content.IsText() {
			continue
		}
		for _, part := range slices.Backward(m.Content.Parts()) {
			switch {
			case part.Type != "image_url":
			case len(part.Data) > 0:
				return pictureID(base64.StdEncoding.EncodeToString(part.Data))
			case part.ImageURL != nil:
				return pictureID(part.ImageURL.URL)
			}
		}
	}
	return ""
}

// namedPicture follows the position in a refusal through the request that was
// refused, such as messages.150.content.0.image.source.base64.data or
// input[3].content[1].image_url. Some steps name the kind of the value they
// stand on and are not members of it.
func namedPicture(body []byte, text string) string {
	paths := rejectedPath.FindAllString(text, 4)
	if len(paths) == 0 {
		return ""
	}
	var root any
	if json.Unmarshal(body, &root) != nil {
		return ""
	}
	for _, path := range paths {
		at, ok := root, true
		for _, step := range pathStep.FindAllString(path, -1) {
			if at, ok = pathMember(at, step); !ok {
				break
			}
		}
		if ok {
			if payload := picturePayload(at); payload != "" {
				return pictureID(payload)
			}
		}
	}
	return ""
}

func pathMember(at any, step string) (any, bool) {
	switch at := at.(type) {
	case []any:
		i, err := strconv.Atoi(step)
		if err != nil || i >= len(at) {
			return nil, false
		}
		return at[i], true
	case map[string]any:
		for name, member := range at {
			if strings.EqualFold(name, step) {
				return member, true
			}
		}
		kind, _ := at["type"].(string)
		return at, strings.EqualFold(kind, step)
	}
	return nil, false
}

func picturePayload(at any) string {
	switch at := at.(type) {
	case string:
		return at
	case map[string]any:
		for _, name := range []string{"source", "inlineData", "image_url", "data", "url"} {
			if member, ok := at[name]; ok {
				return picturePayload(member)
			}
		}
	}
	return ""
}
