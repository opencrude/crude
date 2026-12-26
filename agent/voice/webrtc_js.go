//go:build js

package voice

import (
	"context"
	"errors"
)

// A browser build runs no voice services: Crude's core holds the call.
func (c *Client) dialWebRTC(context.Context, ConversationConfig) (Conversation, error) {
	return nil, errors.New("ChatGPT voice runs on Crude's core, not in the browser")
}
