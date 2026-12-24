package viewmodel

import (
	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/internal/logger"
	"crude/tui/chatprojection"
	"crude/tui/theme"
	"crude/types/conversation"
	"crude/workspace/transcript"
)

// Small conversations do not need a worker or a second message delivery.
const initialChatProjectionThreshold = 512

// initialChatProjection is the source fence of one cold projection. The
// worker receives detached rows and never reads the owner or its renderers.
type initialChatProjection struct {
	source              *transcript.Conversation
	generation, version uint64
	scroll              bool
}

type initialChatProjectionReadyMsg struct {
	agent    string
	owner    *subPaneProjection
	request  *initialChatProjection
	renderer *chatprojection.Renderer
}

func (m *App) queueInitialChatProjection(agent string, p *subPaneProjection, source *transcript.Conversation, scroll bool, seed shellport.ConversationSeed) bool {
	if p.initial != nil {
		p.initial.scroll = p.initial.scroll || scroll
		return true
	}
	if p.source != nil || source.Len() < initialChatProjectionThreshold || m.eventBus == nil {
		return false
	}
	reg := m.subPaneProjections
	if len(seed.Messages) != source.Len() {
		seed = shellport.ConversationSeed{Messages: source.Messages()}
	}
	request, command := prepareInitialChatProjection(agent, p, source, reg.Theme(), m.ws.Username(), reg.projectRoot, scroll, m.chatBrief(), seed)
	p.initial = request
	m.runDetachedAsyncCmd(command)
	return true
}

func prepareInitialChatProjection(agent string, owner *subPaneProjection, source *transcript.Conversation, th *theme.Theme, username, root string, scroll, brief bool, seed shellport.ConversationSeed) (*initialChatProjection, tea.Cmd) {
	request := &initialChatProjection{
		source: source, generation: source.SourceGeneration(), version: source.Version(), scroll: scroll,
	}
	version, generation := request.version, request.generation
	return request, func() (result tea.Msg) {
		ready := initialChatProjectionReadyMsg{agent: agent, owner: owner, request: request}
		defer func() {
			if recovered := recover(); recovered != nil {
				logger.RecoveredPanic("prepare initial chat projection", recovered)
				result = ready
			}
		}()
		renderer := chatprojection.NewRenderer(th)
		renderer.SetUsername(username)
		renderer.SetProjectRoot(root)
		renderer.SetBrief(brief)
		renderer.SyncMessages(initialChatMessages(seed), version, generation)
		ready.renderer = renderer
		return ready
	}
}

func initialChatMessages(seed shellport.ConversationSeed) []conversation.ChatMessage {
	if seed.Order == nil {
		return ChatMessagesFromViews(seed.Messages)
	}
	index := make(map[string]int, len(seed.Order))
	for i, id := range seed.Order {
		index[id] = i
	}
	rows := make([]conversation.ChatMessage, len(seed.Messages))
	for _, row := range seed.Messages {
		rows[index[row.InternalID]] = chatMessageFromCanonical(row)
	}
	return rows
}

func (m *App) installInitialChatProjection(msg initialChatProjectionReadyMsg) {
	p := m.subPaneProjections.Existing(msg.agent)
	if p == nil || p != msg.owner || p.initial != msg.request {
		return
	}
	p.initial = nil
	node := m.ws.AgentMgr().Node(msg.agent)
	if node == nil || node.State == nil || node.State.Messages == nil {
		return
	}
	source, scroll := node.State.Messages, msg.request.scroll
	if msg.renderer == nil {
		// Leave the canonical conversation intact. A synchronous retry uses
		// the ordinary projection path and the runtime's panic reporting.
		m.subPaneProjections.SyncFromWorkspace(msg.agent, source, scroll)
		m.presentAgentThoughts(msg.agent)
		return
	}
	if !canInstallInitialChat(source, msg.request) ||
		source.Version() != msg.request.version && !syncConversationChanges(msg.renderer, source) {
		m.syncAgentMessages(msg.agent, scroll)
		return
	}
	// The draft, pane scroll model, interaction state and source remain owned
	// by this shell. Only the unpublished message renderer changes hands.
	m.adoptInitialChatRenderer(msg.agent, p, msg.renderer, source, scroll)
	m.presentAgentThoughts(msg.agent)
}

func canInstallInitialChat(source *transcript.Conversation, request *initialChatProjection) bool {
	return source == request.source && source.SourceGeneration() == request.generation && source.Version() >= request.version
}

func (m *App) adoptInitialChatRenderer(agent string, p *subPaneProjection, renderer *chatprojection.Renderer, source *transcript.Conversation, scroll bool) {
	p.source, p.renderer = source, renderer
	registry := m.subPaneProjections
	if renderer.Theme() != registry.Theme() {
		renderer.SetTheme(registry.Theme())
	}
	renderer.SetUsername(m.ws.Username())
	renderer.SetProjectRoot(registry.projectRoot)
	renderer.SetPictures(registry.pictures)
	renderer.SetSubPaneContentFn(m.subPaneContentForRegistry(registry.ForOwner(agent)))
	renderer.BindPaneScroll(p.scroll)
	if scroll {
		renderer.ScrollToBottom()
	}
}
