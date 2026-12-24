package provider

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"
)

// An authenticated model list is weaker evidence than a rejected request.
// Both live in the connection's learned-limit store, never in global model
// capabilities. A complete refresh replaces only the listing's evidence.
const listedInputs LearnedLimit = "listed_inputs_v1"

// A model card describes the model, not necessarily the wire used by this
// account. A local decoder or hosted app does not imply raw video support.
var nativeInputs = [...]struct {
	kind, part string
	limit      LearnedLimit
}{
	{ModalityImage, "image_url", noImage},
	{ModalityPDF, "document", noPDF},
	{ModalityVideo, "video", noVideo},
	{ModalityAudio, "audio", noAudio},
}

// SetInputModalities snapshots the resolved role's inputs for this model.
// Nil leaves support unspecified. An explicit empty list means text only.
func (p *Provider) SetInputModalities(inputs []string) {
	p.inputModel, p.inputModalities = p.Model, slices.Clone(inputs)
}

// InputModalities returns a detached selection for local preview generation.
func (p *Provider) InputModalities(model string) []string {
	if p == nil || p.inputModel != model {
		return nil
	}
	return slices.Clone(p.inputModalities)
}

func (c *Client) applyInputLimits(models []ModelInfo) {
	standard := c.proto.Info().ID
	store := activeLearnedLimits()
	for i := range models {
		m := &models[i]
		key := c.featureKey(m.ID)
		key.kind = noMedia
		onlyText := key.scope != "" && store.get(key) != 0
		for _, input := range nativeInputs {
			key.kind = input.limit
			if !onlyText && ProtocolSupportsModality(standard, input.kind) && (key.scope == "" || store.get(key) == 0) {
				continue
			}
			if m.InputSupport == nil {
				m.InputSupport = make(map[string]bool)
			}
			m.InputSupport[input.kind] = false
		}
	}
}

// Stable values in learned_request_limits. One means listed but unrestricted
// (or unknown); zero means the connection has not been checked.
const (
	listedModel = 1 << iota
	listedNoAudio
	listedNoImages
	listedNoPDF
	listedNoVideo
)

func (c *Client) inputKey(model string) learnedLimitKey {
	if c.connection == nil || c.connection.AccountID == "" {
		return learnedLimitKey{}
	}
	scope := c.tierScope
	if scope == "" {
		// Model inputs are not a service-tier feature. Other protocols
		// also return capability evidence, e.g. vision in Ollama tags.
		scope = c.connection.requestScope("model-inputs-v1", "")
	}
	return learnedLimitKey{scope: scope, account: c.connection.AccountID, model: model, kind: listedInputs}
}

func (c *Client) rememberInputs(ctx context.Context, models []ModelInfo) error {
	key := c.inputKey("")
	if key.scope == "" {
		return nil
	}
	entries := make(map[learnedLimitKey]learnedLimitValue, len(models))
	expires := time.Now().Add(modelCatalogRefreshInterval)
	for _, m := range models {
		value := listedModel
		if ok, known := m.InputSupport[ModalityAudio]; known && !ok {
			value |= listedNoAudio
		}
		if ok, known := m.InputSupport[ModalityImage]; known && !ok {
			value |= listedNoImages
		}
		if ok, known := m.InputSupport[ModalityPDF]; known && !ok {
			value |= listedNoPDF
		}
		if ok, known := m.InputSupport[ModalityVideo]; known && !ok {
			value |= listedNoVideo
		}
		if value == listedModel && c.tierScope == "" {
			continue // Only the direct Codex lookup needs a positive cache entry.
		}
		key.model = m.ID
		entries[key] = learnedLimitValue{value, expires}
	}
	store := activeLearnedLimits()
	if err := store.lockFor(c.binding); err != nil {
		return err
	}
	defer store.mu.Unlock()
	if store.db != nil {
		tx, err := store.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }()
		if _, err := tx.ExecContext(ctx, `DELETE FROM learned_request_limits WHERE provider_scope=? AND kind=?`, key.scope, listedInputs); err != nil {
			return err
		}
		for key, entry := range entries {
			if _, err := tx.ExecContext(ctx, `INSERT INTO learned_request_limits(agent_profile,provider_scope,account_id,model_id,kind,value,expires) VALUES('',?,?,?,?,?,?)`,
				key.scope, key.account, key.model, key.kind, entry.value, expires.Unix()); err != nil {
				return err
			}
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	for k := range store.entries {
		if k.scope == key.scope && k.kind == listedInputs {
			delete(store.entries, k)
		}
	}
	maps.Copy(store.entries, entries)
	return nil
}

func (c *Client) excludedInputs(ctx context.Context, req *ChatRequest) modelCap {
	var result modelCap
	if p := c.connection; p != nil && p.inputModel == req.Model && p.inputModalities != nil {
		for kind, bits := range modalityCapBits {
			if !slices.Contains(p.inputModalities, kind) {
				result |= bits.cap
			}
		}
	}
	if !hasMediaInput(req.Messages) {
		return result
	}
	key := c.inputKey(req.Model)
	if key.scope == "" {
		return result
	}
	store := activeLearnedLimits()
	value := store.get(key)
	if value == 0 && c.directCodexRoute() && !c.boundary && !c.overridesInputOrTools() {
		// First media request on a cold direct sign-in. No file data goes to
		// /models. A listing outage is not a reason to block the actual turn.
		lookup, cancel := context.WithTimeout(ctx, listingRequestTimeout)
		_, err := withoutRedirects(c).ListModels(lookup)
		cancel()
		// A miss is only a short in-memory cooldown. Check and insert under
		// one lock so a concurrent successful listing always wins.
		if store.lockFor(c.binding) != nil {
			return result
		}
		if entry := store.entries[key]; time.Now().Before(entry.expires) {
			value = entry.value
		} else if !errors.Is(err, context.Canceled) && ctx.Err() == nil {
			store.entries[key] = learnedLimitValue{listedModel, time.Now().Add(time.Minute)}
		}
		store.mu.Unlock()
	}
	if value&listedNoAudio != 0 {
		result |= CapAudio
	}
	if value&listedNoImages != 0 {
		result |= CapVision
	}
	if value&listedNoPDF != 0 {
		result |= CapPDF
	}
	if value&listedNoVideo != 0 {
		result |= CapVideo
	}
	return result
}

func hasMediaInput(messages []ChatMessage) bool {
	for _, m := range messages {
		if !m.Content.IsText() && (strings.Contains(string(m.Content), `"audio"`) ||
			strings.Contains(string(m.Content), `"video"`) || strings.Contains(string(m.Content), `"image_url"`) ||
			strings.Contains(string(m.Content), `"document"`)) {
			return true
		}
	}
	return false
}
