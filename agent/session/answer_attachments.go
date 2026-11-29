package session

import (
	"context"
	"strings"

	rootprompt "crude/agent/prompt"
	"crude/agent/provider"
	"crude/agent/tools"
)

// answerAttachments resolves the attachments a person added to a question
// answer with the same reader as prompt attachments. The asking model's media
// policy admits each media part. An attachment that cannot be read, or that
// the model cannot take, becomes a note in place, so the answer always reaches
// the model and the run continues.
func (s *Session) answerAttachments(ctx context.Context, ids []string, policy *tools.MediaReadPolicy) []provider.ContentPart {
	if err := ctx.Err(); err != nil {
		return []provider.ContentPart{unavailableAnswerAttachment(ids, "", err.Error())}
	}
	model := ""
	if policy != nil {
		model = policy.Model
	}
	message, _, _, err := s.buildUserMessageWithDisplay(provider.UserInput{ReferenceIDs: ids, Origin: provider.OriginHuman}, model)
	if err != nil {
		return []provider.ContentPart{unavailableAnswerAttachment(ids, "", err.Error())}
	}
	parts := message.Content.Parts()
	out := make([]provider.ContentPart, 0, len(parts))
	for _, part := range parts {
		modality := mediaPartModality(part)
		if modality == "" {
			out = append(out, part)
			continue
		}
		if err := policy.Admits(modality, part.MimeType); err != nil {
			out = append(out, unavailableAnswerAttachment(nil, part.Filename, err.Error()))
			continue
		}
		out = append(out, part)
	}
	return out
}

func unavailableAnswerAttachment(ids []string, label, reason string) provider.ContentPart {
	if label == "" {
		label = "answer attachment"
	}
	return provider.ContentPart{Type: "text", Text: rootprompt.UnavailableAttachment(strings.Join(ids, ","), label, reason)}
}

// mediaPartModality names the input modality of a media part, or "" for text.
func mediaPartModality(part provider.ContentPart) string {
	switch part.Type {
	case "image_url":
		return provider.ModalityImage
	case "document":
		return provider.ModalityPDF
	case "audio":
		return provider.ModalityAudio
	case "video":
		return provider.ModalityVideo
	}
	return ""
}
