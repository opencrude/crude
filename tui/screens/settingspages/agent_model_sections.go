package settingspages

import (
	"strconv"
	"strings"

	"crude/agent/provider"
	"crude/tui/ui"
	"crude/types/setting"
)

const (
	agentAdvancedPrefix      = "agent-advanced/"
	actionAgentAdvanced      = "agents.advanced"
	agentSectionRanking      = "ranking"
	agentSectionCapabilities = "capabilities"
	agentSectionContext      = "context"
	agentSectionSampling     = "sampling"
)

// agentFieldSection groups the Agent Model page into its optional sections.
// The empty result is an always-visible core row.
func agentFieldSection(id string) string {
	switch {
	case id == "ranking" || id == "ranker-enabled" || strings.HasPrefix(id, "ranker-"):
		return agentSectionRanking
	case id == "capabilities" || id == fieldCtxWindow || id == fieldMaxOutput ||
		strings.HasPrefix(id, fieldModalityPrefix) || id == "agent-inherit-modalities":
		return agentSectionCapabilities
	case id == "context-management" || id == fieldContextCompaction || id == fieldContextRetention:
		return agentSectionContext
	case id == "sampling" || id == fieldTemperature || id == fieldTopP:
		return agentSectionSampling
	}
	return ""
}

func agentSectionKnown(section string) bool {
	switch section {
	case agentSectionRanking, agentSectionCapabilities, agentSectionContext, agentSectionSampling:
		return true
	}
	return false
}

func agentSectionTitle(section string) string {
	switch section {
	case agentSectionRanking:
		return "Memory ranking"
	case agentSectionCapabilities:
		return "Model capabilities"
	case agentSectionContext:
		return "Context management"
	case agentSectionSampling:
		return "Sampling"
	}
	return section
}

func agentSectionDescription(section string) string {
	switch section {
	case agentSectionRanking:
		return "Leave the account empty to use Errand's account and model. Open to change the ranking model, type or cadence."
	case agentSectionCapabilities:
		return "Context window, output limit and accepted attachments. Empty values use the model card."
	case agentSectionContext:
		return "When older context is compacted and how much earlier input is kept."
	case agentSectionSampling:
		return "Temperature and top-p overrides. Empty values use the provider default."
	}
	return ""
}

// modelPageField reports whether a field belongs to the Model tab rather than
// Instructions, Tool Access or Suggestions.
func (c *agentCatalog) modelPageField(id string) bool {
	isPrompt := id == "agent-instructions" || id == "agent-description"
	isReview := c.roleIndex == catAutoReviewPolicy && strings.HasPrefix(id, "auto-permission-")
	isTools := isReview || strings.HasPrefix(id, "agent-tool") || strings.HasPrefix(id, "agent-skill") ||
		strings.HasPrefix(id, "agent-access") || id == "agent-file-ownership"
	isSuggest := suggestionField(id)
	return !isPrompt && !isTools && !isSuggest
}

// modelPageFields builds the Model tab. Each optional section shows one
// Advanced disclosure row with a live summary; its fields stay hidden until
// the user opens it. expandAll is used by page Find so hidden fields stay
// searchable.
func (c *agentCatalog) modelPageFields(expandAll bool) []*ui.FieldState {
	if c.draft == nil {
		return nil
	}
	if c.advancedRows == nil {
		c.advancedRows = make(map[string]*ui.FieldState)
	}
	headers := make(map[string]*ui.FieldState)
	sectionFields := make(map[string][]*ui.FieldState)
	for _, field := range c.draft.Fields() {
		if !c.modelPageField(field.ID) {
			continue
		}
		section := agentFieldSection(field.ID)
		if section == "" {
			continue
		}
		if field.Type == ui.FieldSeparator {
			if headers[section] == nil {
				headers[section] = field
			}
			continue
		}
		sectionFields[section] = append(sectionFields[section], field)
	}
	var fields []*ui.FieldState
	emitted := make(map[string]bool)
	for _, field := range c.draft.Fields() {
		if !c.modelPageField(field.ID) {
			continue
		}
		section := agentFieldSection(field.ID)
		if section == "" {
			fields = append(fields, field)
			continue
		}
		if emitted[section] {
			continue
		}
		emitted[section] = true
		if header := headers[section]; header != nil {
			fields = append(fields, header)
		} else {
			fields = append(fields, ui.SeparatorFieldState(section, agentSectionTitle(section)))
		}
		if section == agentSectionRanking {
			if enabled := c.draft.Field("ranker-enabled"); enabled != nil {
				fields = append(fields, enabled)
			}
			fields = append(fields, c.advancedRow(section))
			if expandAll || c.advanced[section] {
				for _, child := range sectionFields[section] {
					if child.ID != "ranker-enabled" {
						fields = append(fields, child)
					}
				}
			}
			continue
		}
		fields = append(fields, c.advancedRow(section))
		if expandAll || c.advanced[section] {
			fields = append(fields, sectionFields[section]...)
		}
	}
	return fields
}

// advancedRow is the single disclosure control shared by rebuilds, so a live
// summary update reaches the mounted field without replacing the form.
func (c *agentCatalog) advancedRow(section string) *ui.FieldState {
	row := c.advancedRows[section]
	if row == nil {
		row = &ui.FieldState{
			ID:     agentAdvancedPrefix + section,
			Type:   ui.FieldNav,
			Target: actionAgentAdvanced,
			Label:  "Advanced",
		}
		c.advancedRows[section] = row
	}
	row.Columns = []string{c.advancedSummary(section)}
	row.Description = agentSectionDescription(section)
	row.Expanded = c.advanced[section]
	if !c.advanced[section] {
		row.Errors = c.hiddenSectionErrors(section)
	} else {
		row.Errors = nil
	}
	return row
}

func (c *agentCatalog) fieldText(id string) string {
	if field := c.draft.Field(id); field != nil {
		return strings.TrimSpace(field.Value.String())
	}
	return ""
}

func (c *agentCatalog) advancedSummary(section string) string {
	switch section {
	case agentSectionRanking:
		return c.rankerSummary()
	case agentSectionCapabilities:
		context := formatSettingCount(c.fieldText(fieldCtxWindow))
		if context == "" {
			context = "default"
		}
		output := formatSettingCount(c.fieldText(fieldMaxOutput))
		if output == "" {
			output = "default"
		}
		var modalities []string
		for _, modality := range provider.KnownModalities() {
			if c.fieldText(fieldModalityPrefix+modality) == "yes" {
				modalities = append(modalities, modalitySummaryLabel(modality))
			}
		}
		attachments := "No attachments"
		if len(modalities) > 0 {
			attachments = strings.Join(modalities, ", ")
		}
		return "Context " + context + " · Output " + output + " · " + attachments
	case agentSectionContext:
		compact := c.fieldText(fieldContextCompaction)
		compaction := "Compact at default"
		switch compact {
		case "":
		case "Auto":
			compaction = "Compact at Auto"
		default:
			compaction = "Compact at " + compact + "%"
		}
		keep := "Keep older default"
		if retention := c.fieldText(fieldContextRetention); retention != "" {
			keep = "Keep older " + formatSettingCount(retention)
		}
		return compaction + " · " + keep
	case agentSectionSampling:
		temperature, topP := c.fieldText(fieldTemperature), c.fieldText(fieldTopP)
		if temperature == "" && topP == "" {
			return "Provider defaults"
		}
		if temperature == "" {
			temperature = "default"
		}
		if topP == "" {
			topP = "default"
		}
		return "Temperature " + temperature + " · Top P " + topP
	}
	return ""
}

func (c *agentCatalog) rankerSummary() string {
	parent := c.model.memoryRankerParent()
	accountID := c.fieldText(fieldRankerAccount)
	modelID := c.fieldText(fieldRankerModel)
	if accountID == "" {
		conn := resolveAgentConnection("", "", parent)
		if conn.model != "" {
			return "Uses Errand · " + conn.model
		}
		if name := setting.AccountName(c.model.accounts, conn.account); name != "" {
			return "Uses Errand · " + name
		}
		return "Uses Errand"
	}
	name := setting.AccountName(c.model.accounts, accountID)
	conn := resolveAgentConnection(accountID, modelID, parent)
	if conn.model == "" {
		return name + " · Choose model"
	}
	return name + " · " + conn.model
}

func (c *agentCatalog) hiddenSectionErrors(section string) []string {
	for _, field := range c.draft.Fields() {
		if field.Type == ui.FieldSeparator || field.Disabled {
			continue
		}
		if agentFieldSection(field.ID) != section {
			continue
		}
		if len(field.Errors) > 0 {
			return []string{field.Errors[0]}
		}
	}
	return nil
}

// refreshAdvancedSummaries updates the mounted disclosure rows after a value
// or model card changes, without rebuilding the form or moving focus.
func (c *agentCatalog) refreshAdvancedSummaries() {
	if c.draft == nil {
		return
	}
	for section, row := range c.advancedRows {
		if row == nil || !agentSectionKnown(section) {
			continue
		}
		row.Columns = []string{c.advancedSummary(section)}
		row.Description = agentSectionDescription(section)
		row.Expanded = c.advanced[section]
		if !c.advanced[section] {
			row.Errors = c.hiddenSectionErrors(section)
		} else {
			row.Errors = nil
		}
	}
}

// expandSectionForField opens the section that owns fieldID when it is hidden.
func (c *agentCatalog) expandSectionForField(fieldID string) bool {
	section := agentFieldSection(fieldID)
	if section == "" || c.advanced[section] {
		return false
	}
	if c.advanced == nil {
		c.advanced = make(map[string]bool)
	}
	c.advanced[section] = true
	return true
}

func (c *agentCatalog) toggleAdvanced(payload any) {
	if c.draft == nil || c.page != "model" {
		return
	}
	id, _ := payload.(string)
	section, ok := strings.CutPrefix(id, agentAdvancedPrefix)
	if !ok || !agentSectionKnown(section) {
		return
	}
	if c.advanced == nil {
		c.advanced = make(map[string]bool)
	}
	c.advanced[section] = !c.advanced[section]
	c.setPageWith("model", id, true)
}

// revealHiddenError expands a collapsed section that holds a validation error
// after an automatic apply, so the failed switch never leaves its error hidden.
func (c *agentCatalog) revealHiddenError() {
	if c.draft == nil || c.page != "model" {
		return
	}
	for _, field := range c.draft.Fields() {
		if !field.HasErrors() || field.Type == ui.FieldSeparator {
			continue
		}
		section := agentFieldSection(field.ID)
		if section == "" || c.advanced[section] {
			continue
		}
		c.advanced[section] = true
		c.setPageWith("model", field.ID, true)
		return
	}
}

func formatSettingCount(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 0 {
		return raw
	}
	digits := strconv.Itoa(n)
	var out strings.Builder
	for i, r := range digits {
		if i > 0 && (len(digits)-i)%3 == 0 {
			out.WriteByte(',')
		}
		out.WriteRune(r)
	}
	return out.String()
}

func modalitySummaryLabel(modality string) string {
	switch modality {
	case provider.ModalityImage:
		return "Images"
	case provider.ModalityPDF:
		return "PDF"
	case provider.ModalityVideo:
		return "Video"
	case provider.ModalityAudio:
		return "Audio"
	}
	return modalityLabel(modality)
}
