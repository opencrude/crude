package kernelruntime

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// Jupyter wire protocol constants
// (https://jupyter-client.readthedocs.io/en/stable/messaging.html#the-wire-protocol).
const (
	wireDelimiter = "<IDS|MSG>"
	wireUsername  = "crude"
	wireVersion   = "5.3"
)

var errBadSignature = errors.New("the kernel message signature does not match")

// header is a Jupyter message header.
type header struct {
	MsgID    string `json:"msg_id"`
	Session  string `json:"session"`
	Username string `json:"username"`
	Date     string `json:"date"`
	MsgType  string `json:"msg_type"`
	Version  string `json:"version"`
}

// message is one decoded Jupyter message. RawHeader and RawParent keep the
// received JSON, so a reply's parent echoes fields this package does not know.
type message struct {
	Identities [][]byte
	Header     header
	Parent     header
	RawHeader  json.RawMessage
	RawParent  json.RawMessage
	Metadata   json.RawMessage
	Content    json.RawMessage
	Buffers    [][]byte
}

// sign returns the lowercase hex HMAC-SHA256 of the parts.
func sign(key []byte, parts ...[]byte) []byte {
	mac := hmac.New(sha256.New, key)
	for _, part := range parts {
		_, _ = mac.Write(part)
	}
	sum := mac.Sum(nil)
	out := make([]byte, hex.EncodedLen(len(sum)))
	hex.Encode(out, sum)
	return out
}

// verify checks a received hex signature in constant time.
func verify(key, signature []byte, parts ...[]byte) bool {
	got := make([]byte, hex.DecodedLen(len(signature)))
	if _, err := hex.Decode(got, signature); err != nil {
		return false
	}
	mac := hmac.New(sha256.New, key)
	for _, part := range parts {
		_, _ = mac.Write(part)
	}
	return hmac.Equal(got, mac.Sum(nil))
}

// newHeader returns a header for a new message of this session.
func newHeader(session, msgID, msgType string) header {
	if msgID == "" {
		msgID = newUUID()
	}
	return header{
		MsgID:    msgID,
		Session:  session,
		Username: wireUsername,
		Date:     time.Now().UTC().Format("2006-01-02T15:04:05.000000Z"),
		MsgType:  msgType,
		Version:  wireVersion,
	}
}

// encodeMessage returns the signed multipart frames of a message. An empty
// RawParent encodes as {}.
func encodeMessage(key []byte, m message) ([][]byte, error) {
	rawHeader := m.RawHeader
	if rawHeader == nil {
		encoded, err := json.Marshal(m.Header)
		if err != nil {
			return nil, err
		}
		rawHeader = encoded
	}
	parent := m.RawParent
	if len(parent) == 0 {
		parent = json.RawMessage("{}")
	}
	metadata := m.Metadata
	if len(metadata) == 0 {
		metadata = json.RawMessage("{}")
	}
	content := m.Content
	if len(content) == 0 {
		content = json.RawMessage("{}")
	}
	frames := make([][]byte, 0, len(m.Identities)+6+len(m.Buffers))
	frames = append(frames, m.Identities...)
	frames = append(frames,
		[]byte(wireDelimiter),
		sign(key, rawHeader, parent, metadata, content),
		rawHeader, parent, metadata, content)
	frames = append(frames, m.Buffers...)
	return frames, nil
}

// decodeMessage verifies and decodes received frames.
func decodeMessage(key []byte, frames [][]byte) (message, error) {
	split := -1
	for i, frame := range frames {
		if bytes.Equal(frame, []byte(wireDelimiter)) {
			split = i
			break
		}
	}
	if split < 0 || len(frames) < split+6 {
		return message{}, errors.New("the kernel message is malformed")
	}
	parts := frames[split+2 : split+6]
	if !verify(key, frames[split+1], parts...) {
		return message{}, errBadSignature
	}
	m := message{
		Identities: frames[:split],
		RawHeader:  json.RawMessage(parts[0]),
		RawParent:  json.RawMessage(parts[1]),
		Metadata:   json.RawMessage(parts[2]),
		Content:    json.RawMessage(parts[3]),
		Buffers:    frames[split+6:],
	}
	if err := json.Unmarshal(parts[0], &m.Header); err != nil {
		return message{}, fmt.Errorf("decode the kernel message header: %w", err)
	}
	if len(bytes.TrimSpace(parts[1])) > 0 {
		if err := json.Unmarshal(parts[1], &m.Parent); err != nil {
			return message{}, fmt.Errorf("decode the kernel message parent: %w", err)
		}
	}
	if m.Header.MsgType == "" {
		return message{}, errors.New("the kernel message has no type")
	}
	return m, nil
}

// newUUID returns a random version 4 UUID.
func newUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// randomHex returns n random bytes as hex.
func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
