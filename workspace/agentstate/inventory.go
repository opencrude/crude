package agentstate

import "crude/types/conversation"

// Node is one node in the agent tree. An orchestrator is a root node
// with children (sub-agents). A sub-agent has a non-nil Parent pointing to
// its orchestrator. All per-agent state lives here; there are no parallel maps.
type Node struct {
	ID       string
	Parent   *Node
	Children []*Node
	State    *State
	Label    string
	Model    string
	Category string
	// PendingConnection is a child's saved selection that waits for its next
	// request boundary. A root's pending change is read from its settings.
	PendingConnection conversation.TurnIdentity
}

// IsOrchestrator returns true for root nodes (Parent == nil).
func (n *Node) IsOrchestrator() bool { return n.Parent == nil }

// IsActive reports whether the agent owns an unfinished turn, including
// provider waits, permission prompts, and tool execution gaps.
func (n *Node) IsActive() bool {
	return n.State != nil && n.State.IsActive()
}

// IsCompleted returns true if the agent finished (success, error, or cancel).
func (n *Node) IsCompleted() bool {
	return n.State != nil && n.State.Completed
}

// Manager owns the agent forest and the flat ID index. Each orchestrator
// is a root so multiple workspace sessions remain independently reachable.
// It owns inventory only; client selection and visibility belong to each shell.
// Its owner serializes all access.
type Manager struct {
	roots []*Node
	byID  map[string]*Node
}

// NewManager creates an empty manager.
func NewManager() *Manager {
	return &Manager{
		byID: make(map[string]*Node),
	}
}

// AddOrchestrator creates a root node and registers it.
func (m *Manager) AddOrchestrator(
	id string,
	state *State,
) *Node {
	node := &Node{
		ID:    id,
		State: state,
	}
	if existing := m.byID[id]; existing != nil {
		m.Remove(id)
	}
	m.roots = append(m.roots, node)
	m.byID[id] = node
	return node
}

// AddSubAgent creates a child node under the given parent.
func (m *Manager) AddSubAgent(id, parentID, label, model, category string, state *State) *Node {
	parent := m.byID[parentID]
	if parent == nil {
		return nil
	}
	node := &Node{
		ID:       id,
		Parent:   parent,
		State:    state,
		Label:    label,
		Model:    model,
		Category: category,
	}
	parent.Children = append(parent.Children, node)
	m.byID[id] = node
	return node
}

// Node returns the node for the given ID, or nil if not found.
func (m *Manager) Node(id string) *Node {
	return m.byID[id]
}

// Remove deletes a node and all its descendants from the tree and index.
func (m *Manager) Remove(id string) {
	node := m.byID[id]
	if node == nil {
		return
	}
	m.removeTree(node)
	if node.Parent == nil {
		for i, root := range m.roots {
			if root == node {
				m.roots = append(m.roots[:i], m.roots[i+1:]...)
				break
			}
		}
	}
}

func (m *Manager) removeTree(node *Node) {
	children := append([]*Node(nil), node.Children...)
	for _, child := range children {
		m.removeTree(child)
	}
	m.removeNode(node)
}

func (m *Manager) removeNode(node *Node) {
	delete(m.byID, node.ID)
	if node.Parent != nil {
		for i, c := range node.Parent.Children {
			if c == node {
				node.Parent.Children = append(node.Parent.Children[:i], node.Parent.Children[i+1:]...)
				break
			}
		}
	}
}

// AllNodes returns every node in the forest (roots + all descendants).
func (m *Manager) AllNodes() []*Node {
	if len(m.roots) == 0 {
		return nil
	}
	var out []*Node
	var walk func(n *Node)
	walk = func(n *Node) {
		out = append(out, n)
		for _, c := range n.Children {
			walk(c)
		}
	}
	for _, root := range m.roots {
		walk(root)
	}
	return out
}

// OrchestratorFor returns the root orchestrator that owns id.
func (m *Manager) OrchestratorFor(id string) *Node {
	node := m.byID[id]
	for node != nil && node.Parent != nil {
		node = node.Parent
	}
	return node
}

// Orchestrators returns all root orchestrators in creation order.
func (m *Manager) Orchestrators() []*Node {
	return append([]*Node(nil), m.roots...)
}

// SubAgents returns the direct children of every orchestrator.
func (m *Manager) SubAgents() []*Node {
	var out []*Node
	for _, root := range m.roots {
		out = append(out, root.Children...)
	}
	return out
}

// AnyActive returns true if any agent in the tree is streaming or thinking.
func (m *Manager) AnyActive() bool {
	for _, n := range m.AllNodes() {
		if n.IsActive() {
			return true
		}
	}
	return false
}

// Count returns the total number of agents (orchestrator + sub-agents),
// regardless of client visibility.
func (m *Manager) Count() int {
	return len(m.byID)
}

// CancellableCount counts turns and compactions that Stop can still cancel.
// Dormant schedules and parked recovery incidents are not running work.
func (m *Manager) CancellableCount() int {
	count := 0
	for _, node := range m.byID {
		if node.State.HasCancellableWork() {
			count++
		}
	}
	return count
}
