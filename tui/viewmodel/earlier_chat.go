package viewmodel

import (
	"context"
	"errors"
	"maps"
	"slices"

	tea "charm.land/bubbletea/v2"

	"crude/agent/sessiondb"
	"crude/core/coreprotocol"
	"crude/core/shellport"
	"crude/tui/chatprojection"
	"crude/tui/rendering"
	"crude/tui/screens/shellchat"
	"crude/types/conversation"
	"crude/workspace"
	"crude/workspace/agentstate"
	"crude/workspace/transcript"
)

type earlierChatProjection struct {
	owner   *workspace.Session
	before  *sessiondb.TranscriptCursor
	rows    []conversation.ChatMessage
	byID    map[string]conversation.Message
	loading bool
	failed  bool // the last read failed: the next one waits for a scroll
}

type earlierChatPageMsg struct {
	agent         string
	owner         *workspace.Session
	projection    *subPaneProjection
	source        *transcript.Conversation
	generation    uint64
	initialBefore sessiondb.TranscriptCursor
	page          coreprotocol.ChatHistoryPage
	prepared      *preparedChatHistory
	err           error
}

type preparedChatHistory struct {
	rows     []conversation.ChatMessage
	byID     map[string]conversation.Message
	renderer *chatprojection.Renderer
}

type lastChatTextMsg struct {
	agent      string
	owner      *workspace.Session
	source     *transcript.Conversation
	generation uint64
	text       string
	codeOnly   bool
	err        error
}

func (m *App) chatCanonicalMessage(agent *agentstate.State, id string) (conversation.Message, bool) {
	if agent == nil || agent.Messages == nil {
		return conversation.Message{}, false
	}
	if row, ok := agent.Messages.Message(id); ok {
		return row, true
	}
	if p := m.subPaneProjections.Existing(agent.ID); p != nil {
		row, ok := p.history.byID[id]
		return row, ok
	}
	return conversation.Message{}, false
}

func (m *App) copyLastChatText(codeOnly bool) tea.Cmd {
	renderer := m.activeMsgList()
	if renderer == nil {
		newFeedbackSink(m).NotifyInfo("Open a chat to copy a response.")
		return nil
	}
	if text := renderer.LastAssistantText(); text != "" {
		m.copyChatResponse(text, codeOnly)
		return nil
	}
	agent := m.AgentView.ActiveID()
	service, ok := m.ws.(shellport.ChatHistory)
	owner := m.ws.SessionForAgent(agent)
	p := m.subPaneProjections.Existing(agent)
	if !ok || owner == nil || owner.AgentID != agent || owner.HistoryBefore == nil || p == nil || p.source == nil {
		m.copyChatResponse("", codeOnly)
		return nil
	}
	before := owner.HistoryBefore
	if p.history.owner == owner {
		before = p.history.before
	}
	if before == nil {
		m.copyChatResponse("", codeOnly)
		return nil
	}
	result := lastChatTextMsg{agent: agent, owner: owner, source: p.source, generation: p.source.SourceGeneration(), codeOnly: codeOnly}
	return m.clientIOCommand(context.Background(), func(ctx context.Context) tea.Msg {
		for cursor := before; cursor != nil; {
			page, err := service.ReadEarlierChat(ctx, coreprotocol.ChatHistoryRequest{AgentID: agent, Before: cursor, Limit: 128})
			if err != nil {
				result.err = err
				break
			}
			for _, row := range slices.Backward(page.Messages) {
				if row.Role == conversation.RoleAssistant && row.Content != "" {
					result.text = row.Content
					return result
				}
			}
			if page.Before != nil && *cursor == *page.Before {
				result.err = errors.New("history cursor did not advance")
				break
			}
			cursor = page.Before
		}
		return result
	})
}

func (m *App) applyLastChatText(msg lastChatTextMsg) {
	p := m.subPaneProjections.Existing(msg.agent)
	if m.ws == nil || m.AgentView.ActiveID() != msg.agent || m.ws.SessionForAgent(msg.agent) != msg.owner ||
		p == nil || p.source == nil || p.source != msg.source || p.source.SourceGeneration() != msg.generation {
		return
	}
	if msg.err != nil {
		newFeedbackSink(m).NotifyErrorDetail("Cannot read the last response. Try again.", msg.err.Error())
		return
	}
	m.copyChatResponse(msg.text, msg.codeOnly)
}

func (m *App) copyChatResponse(text string, codeOnly bool) {
	if text == "" {
		newFeedbackSink(m).NotifyInfo("No assistant response yet.")
		return
	}
	if codeOnly {
		var ok bool
		_, text, ok = rendering.ExtractLastCodeBlock(text)
		if !ok {
			newFeedbackSink(m).NotifyInfo("The last response has no code block.")
			return
		}
	}
	m.copyToClipboard(text)
}

func chatWithEarlierRows(earlier, live []conversation.ChatMessage) []conversation.ChatMessage {
	if len(earlier) == 0 {
		return live
	}
	return append(slices.Clone(earlier), live...)
}

func (m *App) readEarlierChatOnScroll(msg tea.Msg) tea.Cmd {
	screen := m.chat.screen
	if screen == nil || m.chat.rect.Empty() {
		return nil
	}
	switch msg := msg.(type) {
	case tea.MouseWheelMsg:
		if msg.Button != tea.MouseWheelUp || !m.chat.rect.Contains(msg.X, msg.Y) {
			return nil
		}
	case tea.KeyPressMsg:
		if m.focusTarget() != FocusInput || m.sessionDeckFocused() ||
			(msg.Code != tea.KeyPgUp && (msg.Code != tea.KeyHome || m.composer.input.Value() != "")) {
			return nil
		}
	default:
		return nil
	}
	if screen.ScrollModel().Offset() > screen.ScrollModel().Viewport() {
		return nil
	}
	return m.readEarlierChat(screen, false)
}

// chatAhead is how many rows a phone keeps above the view: more than one flick
// goes, so that a finger does not get to the end of what is there.
const chatAhead = 360

// readChatAhead reads earlier messages before a finger reaches them. It goes on
// until enough rows are above the view: the compact view can fold a page of
// messages into a few lines.
func (m *App) readChatAhead() tea.Cmd {
	screen := m.chat.screen
	if screen == nil || !m.viewer.touch || m.chat.rect.Empty() || screen.ScrollModel().Offset() >= chatAhead {
		return nil
	}
	if p := m.subPaneProjections.Existing(screen.AgentID()); p == nil || p.history.failed {
		return nil
	}
	return m.readEarlierChat(screen, false)
}

func (m *App) readEarlierChat(screen *shellchat.Screen, all bool) tea.Cmd {
	if screen == nil || m.ws == nil {
		return nil
	}
	service, ok := m.ws.(shellport.ChatHistory)
	if !ok {
		return nil
	}
	agent := screen.AgentID()
	owner := m.ws.SessionForAgent(agent)
	p := m.subPaneProjections.Existing(agent)
	if owner == nil || owner.AgentID != agent || owner.HistoryBefore == nil || p == nil || p.source == nil {
		return nil
	}
	if p.history.owner != owner {
		p.history = earlierChatProjection{owner: owner, before: owner.HistoryBefore}
	}
	if p.history.loading || p.history.before == nil {
		return nil
	}
	p.history.loading = true
	before := *p.history.before
	result := earlierChatPageMsg{agent: agent, owner: owner, projection: p, source: p.source,
		generation: p.source.SourceGeneration(), initialBefore: before}
	var prepare func([]conversation.Message) *preparedChatHistory
	// One more page is a short update of the rows that are there, which stay
	// laid out. Only the whole history, for a search, is worth a new projection.
	if all {
		prepare = m.prepareChatHistory(p, p.history)
	}
	return m.clientIOCommand(context.Background(), func(ctx context.Context) tea.Msg {
		var pages [][]conversation.Message
		for cursor := &before; cursor != nil; {
			page, err := service.ReadEarlierChat(ctx, coreprotocol.ChatHistoryRequest{AgentID: agent, Before: cursor, Limit: 128})
			if err != nil {
				result.err = err
				break
			}
			pages = append(pages, page.Messages)
			result.page.Before = page.Before
			if page.Before != nil && *cursor == *page.Before {
				result.err = errors.New("history cursor did not advance")
				break
			}
			if !all || page.Before == nil {
				break
			}
			cursor = page.Before
		}
		for _, page := range slices.Backward(pages) {
			result.page.Messages = append(result.page.Messages, page...)
		}
		if prepare != nil && result.err == nil && ctx.Err() == nil {
			result.prepared = prepare(result.page.Messages)
		}
		return result
	})
}

// prepareChatHistory captures only owner-local inputs. The worker converts
// archived rows and derives their complete activity projection off Update.
func (m *App) prepareChatHistory(p *subPaneProjection, retained earlierChatProjection) func([]conversation.Message) *preparedChatHistory {
	reg := m.subPaneProjections
	th, username, root := reg.Theme(), m.ws.Username(), reg.projectRoot
	live, version := chatMessagesFromConversation(p.source)
	generation, brief := p.source.SourceGeneration(), m.chatBrief()
	return func(rows []conversation.Message) *preparedChatHistory {
		byID := make(map[string]conversation.Message, len(rows)+len(retained.byID))
		maps.Copy(byID, retained.byID)
		liveIDs := make(map[string]bool, len(live))
		for _, row := range live {
			liveIDs[row.InternalID] = true
		}
		older := make([]conversation.ChatMessage, 0, len(rows)+len(retained.rows)+len(live))
		for _, row := range rows {
			if _, duplicate := byID[row.InternalID]; duplicate || liveIDs[row.InternalID] {
				continue
			}
			byID[row.InternalID] = row
			older = append(older, chatMessageFromCanonical(row))
		}
		older = append(older, retained.rows...)
		renderer := chatprojection.NewRenderer(th)
		renderer.SetUsername(username)
		renderer.SetProjectRoot(root)
		renderer.SetBrief(brief)
		renderer.SyncMessages(append(older, live...), version, generation)
		return &preparedChatHistory{rows: older, byID: byID, renderer: renderer}
	}
}

func (m *App) installEarlierChat(msg earlierChatPageMsg) tea.Cmd {
	p := m.subPaneProjections.Existing(msg.agent)
	if m.ws == nil || p == nil || p != msg.projection || p.source == nil || p.source != msg.source ||
		p.source.SourceGeneration() != msg.generation || p.history.before == nil || *p.history.before != msg.initialBefore ||
		m.ws.SessionForAgent(msg.agent) != msg.owner {
		return nil
	}
	p.history.loading, p.history.failed = false, msg.err != nil
	if msg.err != nil {
		newFeedbackSink(m).NotifyErrorDetail("Cannot read earlier messages. Scroll up to try again.", msg.err.Error())
		m.refreshFindReplacePopup()
		return nil
	}
	if prepared := msg.prepared; prepared != nil {
		if p.source.Version() != prepared.renderer.SourceVersion() &&
			!syncConversationChangesWithHistory(prepared.renderer, p.source, prepared.rows) {
			// A gap in the live journal needs a new exact seed, not another
			// read of the history or a full projection on Update.
			p.history.loading = true
			prepare := m.prepareChatHistory(p, p.history)
			return m.clientIOCommand(context.Background(), func(ctx context.Context) tea.Msg {
				if ctx.Err() != nil {
					return nil
				}
				msg.prepared = prepare(msg.page.Messages)
				return msg
			})
		}
		p.history.before, p.history.rows, p.history.byID = msg.page.Before, prepared.rows, prepared.byID
		prepared.renderer.KeepHistoryPresentation(p.renderer)
		m.adoptInitialChatRenderer(msg.agent, p, prepared.renderer, p.source, false)
		m.presentAgentThoughts(msg.agent)
		return m.continueEarlierFind(msg.agent)
	}
	p.history.before = msg.page.Before
	older := make([]conversation.ChatMessage, 0, len(msg.page.Messages))
	if p.history.byID == nil {
		p.history.byID = make(map[string]conversation.Message, len(msg.page.Messages))
	}
	for _, row := range msg.page.Messages {
		_, duplicate := p.history.byID[row.InternalID]
		if !duplicate && p.renderer.MessageByID(row.InternalID) == nil {
			p.history.byID[row.InternalID] = row
			older = append(older, chatMessageFromCanonical(row))
		}
	}
	if len(older) > 0 {
		p.history.rows = append(older, p.history.rows...)
		p.renderer.HoldForHistory()
		live, version := chatMessagesFromConversation(p.source)
		p.renderer.InvalidateSource()
		p.renderer.SyncMessages(chatWithEarlierRows(p.history.rows, live), version, msg.generation)
		m.presentAgentThoughts(msg.agent)
	}
	if next := m.continueEarlierFind(msg.agent); next != nil {
		return next
	}
	// A finger that goes on up needs the next page now, not at the next tick.
	return m.readChatAhead()
}

func (m *App) continueEarlierFind(agent string) tea.Cmd {
	// Find may have opened while a single scroll page was already in flight.
	if screen := m.find.transcript(); screen != nil && m.find.inChat() && screen.AgentID() == agent {
		next := m.readEarlierChat(screen, true)
		m.refreshFindReplacePopup()
		return next
	}
	return nil
}
