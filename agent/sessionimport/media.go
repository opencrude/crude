package sessionimport

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"mime"
	"net/http"
	"strings"
)

// recordMedia finds the attachments that a message's source records carry
// with their bytes, such as an image that the person pasted. Agents write
// them in a few shapes, whatever the rest of their format:
//
//	{"type":"image","source":{"type":"base64","media_type":...,"data":...}}  Claude
//	{"type":"input_image","image_url":"data:image/png;base64,..."}          Codex
//	{"type":"image","data":...,"mimeType":...}                               Pi
//	{"inlineData":{"mimeType":...,"data":...}}                               Gemini
//	{"type":"file","mime":...,"url":"data:...","filename":...}               OpenCode
//	{"name":...,"mime":...,"data":...}                                       OpenCode 2
//
// An attachment that a record names only by its path is not read: the file
// is outside the agent's folder and may have changed. Each attachment is kept
// once per message.
func recordMedia(records []json.RawMessage) []Part {
	var out []Part
	seen := make(map[[32]byte]bool)
	add := func(part Part) {
		sum := sha256.Sum256(part.Data)
		if seen[sum] {
			return
		}
		seen[sum] = true
		out = append(out, part)
	}
	for _, record := range records {
		var value any
		decoder := json.NewDecoder(bytes.NewReader(record))
		decoder.UseNumber()
		if decoder.Decode(&value) != nil {
			continue
		}
		walkMedia(value, add)
	}
	return out
}

func walkMedia(value any, add func(Part)) {
	switch v := value.(type) {
	case map[string]any:
		if part, ok := mediaPart(v); ok {
			add(part)
			return
		}
		for _, child := range v {
			walkMedia(child, add)
		}
	case []any:
		for _, child := range v {
			walkMedia(child, add)
		}
	}
}

func mediaPart(m map[string]any) (Part, bool) {
	text := func(o map[string]any, key string) string {
		s, _ := o[key].(string)
		return s
	}
	object := func(o map[string]any, key string) map[string]any {
		child, _ := o[key].(map[string]any)
		return child
	}
	name := firstNonEmpty(text(m, "filename"), text(m, "name"))
	if inline := object(m, "inlineData"); inline != nil {
		return encodedPart(text(inline, "data"), text(inline, "mimeType"), name)
	}
	switch text(m, "type") {
	case "":
		if mediaType := text(m, "mime"); mediaType != "" && text(m, "data") != "" {
			return encodedPart(text(m, "data"), mediaType, name)
		}
	case "image":
		if source := object(m, "source"); source != nil {
			if text(source, "type") == "base64" {
				return encodedPart(text(source, "data"), text(source, "media_type"), name)
			}
			return dataURLPart(text(source, "url"), name)
		}
		return encodedPart(text(m, "data"), firstNonEmpty(text(m, "mimeType"), text(m, "mime_type"), text(m, "media_type")), name)
	case "input_image", "image_url":
		url := text(m, "image_url")
		if url == "" {
			url = text(object(m, "image_url"), "url")
		}
		return dataURLPart(url, name)
	case "file", "input_file":
		if part, ok := dataURLPart(firstNonEmpty(text(m, "url"), text(m, "file_data")), name); ok {
			return part, true
		}
		return encodedPart(text(m, "data"), firstNonEmpty(text(m, "mime"), text(m, "mimeType")), name)
	}
	return Part{}, false
}

// dataURLPart reads a data: URL with base64 bytes.
func dataURLPart(url, name string) (Part, bool) {
	rest, ok := strings.CutPrefix(url, "data:")
	if !ok {
		return Part{}, false
	}
	header, data, ok := strings.Cut(rest, ",")
	if !ok || !strings.HasSuffix(header, ";base64") {
		return Part{}, false
	}
	return encodedPart(data, strings.TrimSuffix(header, ";base64"), name)
}

// encodedPart decodes base64 bytes into an image, audio or file part. The
// kind comes from the media type, or from the bytes when the record names
// none.
func encodedPart(data, mediaType, name string) (Part, bool) {
	if data == "" {
		return Part{}, false
	}
	raw, err := base64.StdEncoding.DecodeString(data)
	if err != nil {
		if raw, err = base64.RawStdEncoding.DecodeString(data); err != nil {
			return Part{}, false
		}
	}
	if len(raw) == 0 {
		return Part{}, false
	}
	if mediaType == "" {
		mediaType = http.DetectContentType(raw)
	}
	if parsed, _, err := mime.ParseMediaType(mediaType); err == nil {
		mediaType = parsed
	}
	kind := PartFile
	switch {
	case strings.HasPrefix(mediaType, "image/"):
		kind = PartImage
	case strings.HasPrefix(mediaType, "audio/"):
		kind = PartAudio
	}
	return Part{Kind: kind, MimeType: mediaType, Data: raw, Name: name}, true
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}
