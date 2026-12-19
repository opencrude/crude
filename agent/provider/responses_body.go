package provider

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"crude/internal/retry"
)

var errInvalidResponseStream = errors.New("the provider did not return a complete response")

// readCompletionBody returns one bounded response object. Codex requires a
// stream even for callers that ask for a single completion. Never infer a
// successful response from text deltas or the end of the HTTP body.
func (c *Client) readCompletionBody(resp *http.Response) ([]byte, error) {
	defer resp.Body.Close()
	data, err := readBounded(resp.Body, c.dial.MaxResponseBytes)
	if err != nil {
		return nil, err
	}
	// Some ChatGPT responses omit the SSE media type. Match the body, not
	// the header. Keep ordinary JSON (including compact replies) untouched.
	switch c.proto.(type) {
	case *OpenAIResponsesStandard, *CodexStandard:
		if bytes.HasPrefix(bytes.TrimSpace(data), []byte("{")) {
			return data, nil
		}
	default:
		return data, nil
	}
	data, err = responsesStreamBody(data, c.proto)
	if err != nil && strings.EqualFold(strings.TrimSpace(resp.Header.Get("x-should-retry")), "false") {
		err = &streamRetryVetoError{cause: err}
	}
	if rejection := RejectedAccount(err); rejection != nil {
		now := time.Now()
		if delay, ok := retry.AdvisedDelay(resp, now); ok {
			rejection.RecheckAt = now.Add(delay)
		}
		return nil, rejection
	}
	return data, err
}

// A rate-limit failure as the first event rejects the write. Once any
// earlier event has arrived, the same failure cannot rule out paid work.
type firstEventRateLimit struct{ *APIError }

func (e *firstEventRateLimit) Unwrap() error { return e.APIError }

// responsesStreamBody rebuilds the final Responses object from a streamed
// body. Completed output items fill an empty final output. The wire's own
// decoder classifies a failure, just as it does for an ordinary request.
func responsesStreamBody(data []byte, proto Protocol) ([]byte, error) {
	var final map[string]any
	var items []any
	reader := NewSSEReader(bytes.NewReader(data))
	for first := true; ; first = false {
		frame, err := reader.Next()
		if errors.Is(err, io.EOF) || bytes.Equal(bytes.TrimSpace(frame.Data), []byte("[DONE]")) {
			break
		}
		if err != nil {
			return nil, err
		}
		var event struct {
			Type     string
			Item     any
			Response map[string]any
		}
		if json.Unmarshal(frame.Data, &event) != nil {
			return nil, errInvalidResponseStream
		}
		kind := firstNonEmpty(event.Type, frame.Event)
		switch kind {
		case "response.output_item.done":
			items = append(items, event.Item)
		case "response.completed", "response.incomplete":
			if final != nil || event.Response == nil || event.Response["status"] != strings.TrimPrefix(kind, "response.") {
				return nil, errInvalidResponseStream
			}
			final = event.Response
		case "error", "response.failed", "response.cancelled":
			_, cause := proto.NewStreamDecoder().Decode(frame)
			if cause == nil {
				return nil, errInvalidResponseStream
			}
			var api *APIError
			if first && errors.As(cause, &api) && (rateLimitAPIError(api.codes()) || quotaAPIError(api.codes())) {
				return nil, &firstEventRateLimit{api}
			}
			return nil, cause
		}
	}
	if final == nil {
		return nil, errInvalidResponseStream
	}
	if output, _ := final["output"].([]any); len(output) == 0 {
		final["output"] = items
	}
	return json.Marshal(final)
}
