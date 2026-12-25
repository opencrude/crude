package tools

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"mime"
	"slices"
	"strings"

	"crude/agent/provider"
	"crude/internal/logger"
)

// AdmitBytes validates inline bytes without opening a path or fetching a URI.
// A picture that the wire cannot carry is converted or made smaller. It shares
// read_file's model and wire admission owner.
func (p *MediaReadPolicy) AdmitBytes(ctx context.Context, name, declared string, data []byte) (provider.ContentPart, error) {
	if len(data) == 0 {
		return provider.ContentPart{}, fmt.Errorf("empty media block")
	}
	if p == nil {
		return provider.ContentPart{}, fmt.Errorf("media input is disabled: no active model policy")
	}
	declared, _, err := mime.ParseMediaType(declared)
	if err != nil {
		return provider.ContentPart{}, fmt.Errorf("invalid media MIME: %w", err)
	}
	limit := provider.MaxImageFileSizeFor(p.Model)
	if strings.HasPrefix(declared, "image/") && strings.HasPrefix(provider.MediaMIME(data), "image/") && p.enabled(provider.ModalityImage) {
		// A wrong file extension is common and harmless: the bytes decide.
		if data, declared, err = provider.PreparePicture(ctx, p.Standard, data, limit); err != nil {
			return provider.ContentPart{}, err
		}
	}
	if int64(len(data)) > limit {
		return provider.ContentPart{}, fmt.Errorf("media exceeds model %q byte limit", p.Model)
	}
	actual := provider.MediaMIME(data)
	switch declared {
	case "audio/x-wav", "audio/wave":
		declared = "audio/wav"
	case "audio/x-m4a":
		declared = "audio/mp4"
	case "audio/mp3":
		declared = "audio/mpeg"
	}
	if actual != declared {
		return provider.ContentPart{}, fmt.Errorf("media MIME %q does not match bytes (%q)", declared, actual)
	}
	var modality string
	switch {
	case strings.HasPrefix(actual, "image/"):
		modality = provider.ModalityImage
	case actual == "application/pdf":
		modality = provider.ModalityPDF
	case strings.HasPrefix(actual, "audio/"):
		modality = provider.ModalityAudio
	case strings.HasPrefix(actual, "video/"):
		modality = provider.ModalityVideo
	default:
		return provider.ContentPart{}, fmt.Errorf("unsupported media MIME %q", actual)
	}
	if err := p.Admits(modality, actual); err != nil {
		return provider.ContentPart{}, err
	}
	part := provider.ContentPart{Type: mediaPartType(modality), MimeType: actual, Filename: baseNameOf(name)}
	if modality == provider.ModalityImage {
		part.ImageURL = &provider.ImageURL{URL: "data:" + actual + ";base64," + base64.StdEncoding.EncodeToString(data)}
	} else {
		part.Data = bytes.Clone(data)
	}
	return part, nil
}

// Admits reports whether the active model and wire take media of this
// modality and MIME type. read_file, MCP media and question attachments share
// this one rule.
func (p *MediaReadPolicy) Admits(modality, mime string) error {
	if p == nil {
		return fmt.Errorf("media input is disabled: no active model policy")
	}
	if !p.enabled(modality) {
		return fmt.Errorf("%s input is disabled for model %q", modality, p.Model)
	}
	if !provider.ProtocolSupportsMedia(p.Standard, modality, mime) {
		return fmt.Errorf("protocol %q cannot carry %s MIME %q", p.Standard, modality, mime)
	}
	return nil
}

// NeedsPreview chooses a local sample only when a native clip cannot be
// delivered and the active route explicitly accepts images.
func (p *MediaReadPolicy) NeedsPreview(modality, mime string) bool {
	return (modality == provider.ModalityVideo || modality == provider.ModalityAudio) && p.Admits(modality, mime) != nil && p.Admits(provider.ModalityImage, "image/png") == nil
}

func (p *MediaReadPolicy) enabled(modality string) bool {
	if p.Modalities != nil {
		return slices.Contains(p.Modalities, modality)
	}
	ok, _ := provider.ModalityCapability(p.Model, modality)
	return ok
}

// MediaReadPolicy carries the model capability snapshot read_file needs to
// decide between attaching a binary media file and refusing it explicitly.
// Without a policy the model's media capability is unknown, so every binary
// read fails closed.
type MediaReadPolicy struct {
	// Model is the active model ID used for capability lookup and limits.
	Model string
	// Standard is the resolved wire protocol ID (openai, openai-responses,
	// anthropic, ollama, codex); attachment encoding differs per protocol.
	Standard string
	// Modalities is the exact per-turn override. Nil inherits the catalog;
	// an explicit empty slice disables every media modality.
	Modalities []string
	replay     previewCache
}

// mediaRefusal renders the explicit, actionable refusal for a binary the
// active model cannot consume.
func (p *MediaReadPolicy) mediaRefusal(path, modality, mime string, size int64) string {
	modalityLabel := modality
	if modalityLabel == "" {
		modalityLabel = "unrecognized binary"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Error: binary file detected: %s (%d bytes).", path, size)
	fmt.Fprintf(&b, " This file is a %s attachment (MIME %s) and the model %q does not advertise %s input.",
		modalityLabel, mime, p.Model, modalityLabel)
	fmt.Fprintf(&b, " Enable the %s capability for this model in settings, or use execute_command to convert or extract text from it.", modalityLabel)
	return b.String()
}

// tryMediaAttachment classifies path and, when the model supports the file's
// modality, reads it (bounded by the per-model size cap) and appends a
// ContentPart to the policy's attachment list. Returns:
//   - handled: true when the file was recognised as media (attached or
//     explicitly refused); read_file must not fall through to generic
//     binary handling.
//   - result: the user-visible tool result text.
func (p *MediaReadPolicy) tryMediaAttachment(ctx context.Context, path string, lg *logger.Logger, preview bool, start int) (handled bool, result string, attachments []provider.ContentPart) {
	modality, mime, ok := provider.MediaModalityFromPath(path)
	if !ok {
		return false, "", nil
	}
	if p == nil {
		return true, fmt.Sprintf("Error: binary file detected: %s — cannot read binary files, use execute_command instead", path), nil
	}
	supported := p.enabled(modality)
	if modality == provider.ModalityVideo || modality == provider.ModalityAudio {
		if preview || p.NeedsPreview(modality, mime) {
			data, err := readMediaBounded(path, provider.MaxImageFileSizeFor(p.Model))
			if err != nil {
				return true, fmt.Sprintf("Error: reading %s: %v", path, err), nil
			}
			// Keep the immutable source for interval reads. Only the outgoing
			// request substitutes frames on an image-only transport. Explicit
			// previews and disabled video inputs never retain a recording.
			if !preview && start == 0 && modality == provider.ModalityVideo {
				part := provider.ContentPart{Type: modality, MimeType: mime, Filename: baseNameOf(path), Data: data}
				if p.CanReadVideo(part) {
					return true, fmt.Sprintf("%s: local video for frame inspection (%s, %d bytes).", path, mime, len(data)), []provider.ContentPart{part}
				}
			}
			summary, parts, err := p.Preview(ctx, mime, data, start)
			if err != nil && !supported {
				// The model cannot take the file itself either: refuse it
				// and say why no preview was made.
				return true, p.mediaRefusal(path, modality, mime, int64(len(data))) +
					fmt.Sprintf(" No preview could be made: %v.", err), nil
			}
			if err != nil {
				return true, fmt.Sprintf("Error: previewing %s: %v", path, err), nil
			}
			return true, path + ": " + summary, parts
		}
	}
	if !supported {
		if lg != nil {
			lg.Warn("TOOL", "media_refused", "path", path, "modality", modality, "model", p.Model)
		}
		size := fileSizeOf(path)
		return true, p.mediaRefusal(path, modality, mime, size), nil
	}
	limit := provider.MaxImageFileSizeFor(p.Model)
	if modality == provider.ModalityImage && provider.ProtocolSupportsModality(p.Standard, modality) {
		limit = max(limit, provider.MaxPictureSource) // AdmitBytes makes it fit.
	} else if !provider.ProtocolSupportsMedia(p.Standard, modality, mime) {
		return true, fmt.Sprintf(
			"Error: %s input is enabled for model %q, but protocol %q cannot carry %s attachments with MIME %q. Convert or extract the file before retrying.",
			modality, p.Model, p.Standard, modality, mime,
		), nil
	}
	data, err := readMediaBounded(path, limit)
	if err != nil {
		return true, fmt.Sprintf("Error: reading %s: %v", path, err), nil
	}
	part, err := p.AdmitBytes(ctx, path, mime, data)
	if err != nil {
		return true, fmt.Sprintf("Error: reading %s: %v", path, err), nil
	}
	if lg != nil {
		lg.Info("TOOL", "media_attached", "path", path, "modality", modality, "bytes", len(data))
	}
	return true, fmt.Sprintf("%s read as %s attachment (%s, %d bytes) — attached to this tool result.",
		path, modality, part.MimeType, len(data)), []provider.ContentPart{part}
}

// mediaPartType maps a modality to the neutral ContentPart type used across
// protocols; encoders translate these to wire shapes.
func mediaPartType(modality string) string {
	switch modality {
	case provider.ModalityPDF:
		return "document"
	case provider.ModalityVideo:
		return "video"
	case provider.ModalityAudio:
		return "audio"
	default:
		return "image_url"
	}
}

func baseNameOf(path string) string {
	if index := strings.LastIndexAny(path, "/\\"); index >= 0 && index+1 < len(path) {
		return path[index+1:]
	}
	return path
}

// mediaPolicyFor resolves the effective policy; nil means media capability is
// unknown and binaries are refused.
func mediaPolicyFor(opts *ToolOptions) *MediaReadPolicy {
	if opts == nil || opts.Media == nil {
		return nil
	}
	return opts.Media
}
