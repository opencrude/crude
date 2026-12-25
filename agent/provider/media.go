package provider

import (
	"bytes"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
)

// ValidateImageBytes checks the media signature against its declared MIME.
// In particular, encoded text is never accepted as an image file. This does not
// promise that a remote provider supports every feature of a matching codec.
func ValidateImageBytes(mime string, data []byte) error {
	if len(data) == 0 || !strings.HasPrefix(mime, "image/") || MediaMIME(data) != mime {
		return fmt.Errorf("invalid image bytes for %q", mime)
	}
	return nil
}

// MediaModalityFromPath maps a file path to the canonical input modality it
// represents (provider.ModalityImage/PDF/Video/Audio) and its MIME type.
// The second return value reports whether the path is a recognised media
// attachment candidate at all; plain documents and unknown binaries are not.
func MediaModalityFromPath(path string) (modality, mime string, ok bool) {
	ext := strings.ToLower(filepath.Ext(path))
	if m, known := ImageMimeFromExt(ext); known {
		return ModalityImage, m, true
	}
	switch ext {
	case ".pdf":
		return ModalityPDF, "application/pdf", true
	case ".webm":
		if m, mime, ok := sniffedMediaModality(path); ok && mime == "audio/webm" {
			return m, mime, true
		}
		return ModalityVideo, "video/webm", true
	case ".mp4", ".mov", ".mkv", ".avi", ".m4v":
		return ModalityVideo, videoMimeFromExt(ext), true
	case ".weba", ".opus", ".wav", ".mp3", ".m4a", ".ogg", ".flac", ".aac":
		return ModalityAudio, audioMimeFromExt(ext), true
	}
	// Extension unknown: sniff the content before deciding.
	return sniffedMediaModality(path)
}

// videoMimeFromExt maps a video extension to its MIME type.
func videoMimeFromExt(ext string) string {
	switch ext {
	case ".mp4", ".m4v":
		return "video/mp4"
	case ".mov":
		return "video/quicktime"
	case ".mkv":
		return "video/x-matroska"
	case ".avi":
		return "video/x-msvideo"
	default:
		return "application/octet-stream"
	}
}

// audioMimeFromExt maps an audio extension to its MIME type.
func audioMimeFromExt(ext string) string {
	switch ext {
	case ".wav":
		return "audio/wav"
	case ".mp3":
		return "audio/mpeg"
	case ".m4a":
		return "audio/mp4"
	case ".weba":
		return "audio/webm"
	case ".ogg", ".opus":
		return "audio/ogg"
	case ".flac":
		return "audio/flac"
	case ".aac":
		return "audio/aac"
	default:
		return "application/octet-stream"
	}
}

// MediaMIME is shared by file sniffing and inline media admission. The
// HTTP sniffer omits several common audio signatures and can identify an
// M4A file as video because its compatible brands include MP4.
func MediaMIME(data []byte) string {
	if len(data) >= 12 && string(data[4:8]) == "ftyp" {
		switch string(data[8:12]) {
		case "avif", "avis":
			return "image/avif"
		case "heic", "heix", "hevc", "hevx":
			return "image/heic"
		case "mif1", "msf1":
			return "image/heif"
		case "M4A ", "M4B ":
			return "audio/mp4"
		case "qt  ":
			return "video/quicktime"
		case "isom", "iso2", "mp41", "mp42", "avc1", "M4V ":
			return "video/mp4"
		}
	}
	switch {
	case bytes.HasPrefix(data, []byte("II*\x00")), bytes.HasPrefix(data, []byte("MM\x00*")):
		return "image/tiff"
	case bytes.HasPrefix(data, []byte("fLaC")):
		return "audio/flac"
	case len(data) >= 4 && data[0] == 0xff && data[1]&0xf6 == 0xf0:
		return "audio/aac"
	case len(data) >= 4 && data[0] == 0xff && data[1]&0xe6 == 0xe2 && data[1]&0x18 != 8 && data[2]&0xf0 != 0xf0 && data[2]&0x0c != 0x0c:
		return "audio/mpeg"
	case bytes.HasPrefix(data, []byte("OggS")) && (bytes.Contains(data[:min(len(data), 128)], []byte("OpusHead")) || bytes.Contains(data[:min(len(data), 128)], []byte("vorbis"))):
		return "audio/ogg"
	case bytes.HasPrefix(data, []byte{0x1a, 0x45, 0xdf, 0xa3}):
		head := data[:min(len(data), 4096)]
		if bytes.Contains(head, []byte("webm")) {
			if !bytes.Contains(head, []byte("V_VP")) && !bytes.Contains(head, []byte("V_AV1")) && (bytes.Contains(head, []byte("A_OPUS")) || bytes.Contains(head, []byte("A_VORBIS"))) {
				return "audio/webm"
			}
			return "video/webm"
		}
		if !bytes.Contains(head, []byte("matroska")) {
			return http.DetectContentType(data)
		}
		return "video/x-matroska"
	case len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "AVI ":
		return "video/x-msvideo"
	}
	actual := http.DetectContentType(data)
	if actual == "audio/x-wav" || actual == "audio/wave" {
		return "audio/wav"
	}
	return actual
}

// sniffedMediaModality classifies a file whose extension did not identify a
// media type. It reads a bounded head and uses HTTP content sniffing, so a
// renamed screenshot still attaches and a random binary does not.
func sniffedMediaModality(path string) (modality, mime string, ok bool) {
	head := make([]byte, 4096)
	n, readErr := readFileHead(path, head)
	if readErr != nil || n == 0 {
		return "", "", false
	}
	data := head[:n]
	sniffed := MediaMIME(data)
	switch {
	case strings.HasPrefix(sniffed, "image/"):
		return ModalityImage, sniffed, true
	case strings.HasPrefix(sniffed, "video/"):
		return ModalityVideo, sniffed, true
	case strings.HasPrefix(sniffed, "audio/"):
		return ModalityAudio, sniffed, true
	case sniffed == "application/pdf":
		return ModalityPDF, sniffed, true
	}
	return "", "", false
}

// IsMediaPath reports whether a path resolves to a recognised media
// attachment without reading the file.
func IsMediaPath(path string) bool {
	_, _, ok := MediaModalityFromPath(path)
	return ok
}

// ProtocolSupportsModality is the transport contract independent of model
// capability. OpenAI-compatible Chat Completions supports OpenRouter's four
// documented multipart shapes; Responses adds client video and audio URLs;
// Codex accepts the same audio, image and file inputs but not client video;
// Anthropic supports image and PDF document blocks; both Gemini protocols take
// inline image, PDF, audio and video; Ollama supports images. An agent program
// and an app over MCP take pictures as content; the link to them names the file
// of any other attachment, so that the agent can open it. They take no video, so
// Crude gives them pictures of it.
func ProtocolSupportsModality(protocolID, modality string) bool {
	switch protocolID {
	case "openai", "gemini", "gemini-interactions", "openai-responses":
		return modality == ModalityImage || modality == ModalityPDF ||
			modality == ModalityAudio || modality == ModalityVideo
	case "codex":
		return modality == ModalityImage || modality == ModalityPDF || modality == ModalityAudio
	case "anthropic":
		return modality == ModalityImage || modality == ModalityPDF
	case "ollama":
		return modality == ModalityImage
	case AgentProtocolID, DrivenProtocolID:
		return modality == ModalityImage || modality == ModalityPDF || modality == ModalityAudio
	default:
		return false
	}
}

// ProtocolSupportsMedia refines modality support by MIME type so read_file
// fails before a provider request instead of sending a shape the protocol is
// documented to reject.
func ProtocolSupportsMedia(protocolID, modality, mime string) bool {
	if !ProtocolSupportsModality(protocolID, modality) {
		return false
	}
	gemini := protocolID == "gemini" || protocolID == "gemini-interactions"
	switch modality {
	case ModalityImage:
		switch mime {
		case "image/jpeg", "image/png", "image/gif", "image/webp":
			return true
		case "image/heic", "image/heif", "image/avif":
			return gemini
		}
		return protocolID == "ollama"
	case ModalityPDF:
		return mime == "application/pdf"
	case ModalityAudio:
		outside := protocolID == AgentProtocolID || protocolID == DrivenProtocolID
		switch mime {
		case "audio/wav", "audio/mpeg":
			return true
		case "audio/ogg", "audio/mp4", "audio/webm":
			return gemini || outside || protocolID == "openai-responses" || protocolID == "codex"
		case "audio/aac", "audio/flac", "audio/x-m4a":
			return gemini || outside
		}
		return false
	case ModalityVideo:
		switch mime {
		case "video/x-matroska", "video/x-msvideo":
			return protocolID == "openai-responses" || gemini && mime == "video/x-msvideo"
		case "video/mp4", "video/quicktime", "video/webm":
			return true
		}
	}
	return false
}
