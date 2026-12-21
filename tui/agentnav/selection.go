// Package agentnav owns one shell’s local selection and visibility of agents.
package agentnav

import (
	"slices"

	"crude/workspace/agentstate"
)

// Selection is one shell's navigation over a shared inventory. Exact node
// identities prevent a replacement with the same ID inheriting old tab choices.
// It owns no lifecycle, execution, conversation or status state.
//
// Without a profile, roots start visible. Once a client binds its choices,
// inventory alone never opens a tab. All agents remain in the Agents list.
type Selection struct {
	inventory *agentstate.Manager
	selected  *agentstate.Node
	choices   map[*agentstate.Node]agentTabChoice
	// remembered holds this client's saved choices for agents it has not seen
	// in this attachment yet, by durable agent ID. A node adopts its choice the
	// first time the view observes it; until then the choice is kept so it
	// survives being saved again.
	remembered map[string]agentTabChoice
	revision   uint64 // changes whenever a saved choice changes
}

type agentTabChoice uint8

const (
	defaultAgentTab agentTabChoice = iota
	openAgentTab
	minimizeAgentFamily
	minimizeAgentTab
)

// New binds a new local selection to the detached inventory.
func New(inventory *agentstate.Manager) *Selection {
	return &Selection{inventory: inventory, choices: make(map[*agentstate.Node]agentTabChoice)}
}

// maxRememberedAgents bounds the memory of agents this client no longer sees.
const maxRememberedAgents = 512

// Remember installs a profile's explicit tab set before inventory arrives.
// Even an empty set is distinct from a view without a profile.
func (v *Selection) Remember(minimized, opened, tabsOnly []string) {
	if v == nil {
		return
	}
	v.remembered = make(map[string]agentTabChoice, len(minimized)+len(opened)+len(tabsOnly))
	for _, id := range opened {
		v.remembered[id] = openAgentTab
	}
	for _, id := range minimized {
		v.remembered[id] = minimizeAgentFamily
	}
	for _, id := range tabsOnly {
		v.remembered[id] = minimizeAgentTab
	}
}

// Choices returns the choices to save: live nodes first, then remembered
// agents this attachment has not seen, in a stable order.
func (v *Selection) Choices() (minimized, opened, tabsOnly []string) {
	if v == nil {
		return nil, nil, nil
	}
	add := func(id string, choice agentTabChoice) {
		switch choice {
		case minimizeAgentFamily:
			minimized = append(minimized, id)
		case minimizeAgentTab:
			tabsOnly = append(tabsOnly, id)
		case openAgentTab:
			opened = append(opened, id)
		}
	}
	live := make(map[string]bool)
	if v.inventory != nil {
		for _, node := range v.inventory.AllNodes() {
			if node == nil {
				continue
			}
			add(node.ID, v.choice(node))
			live[node.ID] = true
		}
	}
	ids := make([]string, 0, len(v.remembered))
	for id := range v.remembered {
		if !live[id] {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	if extra := len(minimized) + len(opened) + len(tabsOnly) + len(ids) - maxRememberedAgents; extra > 0 {
		ids = ids[min(extra, len(ids)):]
	}
	for _, id := range ids {
		add(id, v.remembered[id])
	}
	return minimized, opened, tabsOnly
}

// Chosen reports whether this client already decided the agent's
// visibility, now or in a remembered attachment. Defaults never override it.
func (v *Selection) Chosen(id string) bool {
	if v == nil || v.inventory == nil {
		return false
	}
	node := v.inventory.Node(id)
	if node == nil {
		_, remembered := v.remembered[id]
		return remembered
	}
	return v.choice(node) != defaultAgentTab
}

// Revision changes whenever a choice worth saving changes.
func (v *Selection) Revision() uint64 {
	if v == nil {
		return 0
	}
	return v.revision
}

func (v *Selection) choice(node *agentstate.Node) agentTabChoice {
	if chosen, ok := v.remembered[node.ID]; ok {
		delete(v.remembered, node.ID)
		v.choices[node] = chosen
	}
	return v.choices[node]
}

// familyHidden reports whether this node's choice also hides its descendants.
func (v *Selection) familyHidden(node *agentstate.Node, choice agentTabChoice) bool {
	return choice == minimizeAgentFamily || choice == defaultAgentTab && (node.Parent != nil || v.remembered != nil)
}

// ActiveNode returns the active agent only while its exact inventory node is current.
func (v *Selection) ActiveNode() *agentstate.Node {
	if v == nil || v.inventory == nil || v.selected == nil || v.inventory.Node(v.selected.ID) != v.selected {
		return nil
	}
	return v.selected
}

// ActiveID returns the active agent ID, or empty when no agent is selected.
func (v *Selection) ActiveID() string {
	if node := v.ActiveNode(); node != nil {
		return node.ID
	}
	return ""
}

// SetActive selects a visible agent in this inventory.
func (v *Selection) SetActive(id string) {
	if v != nil && v.inventory != nil {
		if node := v.inventory.Node(id); node != nil && !v.IsHidden(id) {
			v.selected = node
		}
	}
}

// ClearActive clears the selection without changing visibility.
func (v *Selection) ClearActive() {
	if v != nil {
		v.selected = nil
	}
}

// IsHidden reports whether this agent has a visible tab in this shell.
func (v *Selection) IsHidden(id string) bool {
	if v == nil || v.inventory == nil {
		return false
	}
	target := v.inventory.Node(id)
	for node := target; node != nil; node = node.Parent {
		choice := v.choice(node)
		if v.familyHidden(node, choice) || node == target && choice == minimizeAgentTab {
			return true
		}
	}
	return false
}

// IsMinimized reports an explicit tab or family choice, not a child that
// never had a tab or was closed automatically when it finished.
func (v *Selection) IsMinimized(node *agentstate.Node) bool {
	for current := node; current != nil; current = current.Parent {
		choice := v.choice(current)
		if choice == minimizeAgentFamily || current == node && choice == minimizeAgentTab {
			return true
		}
	}
	return false
}

// SetHidden changes whether this agent and its family are visible.
func (v *Selection) SetHidden(id string, hidden bool) {
	if v == nil || v.inventory == nil {
		return
	}
	node := v.inventory.Node(id)
	if node == nil {
		return
	}
	choice := defaultAgentTab
	if hidden {
		choice = minimizeAgentFamily
	} else if node.Parent != nil || v.remembered != nil {
		choice = openAgentTab
	}
	v.setChoice(node, choice)
}

func (v *Selection) setChoice(node *agentstate.Node, choice agentTabChoice) {
	if v.choice(node) != choice {
		v.revision++
		if choice == defaultAgentTab {
			delete(v.choices, node)
		} else {
			v.choices[node] = choice
		}
	}
	if v.IsHidden(v.ActiveID()) {
		v.ClearActive()
	}
}

// VisibleNodes returns the visible inventory in stable forest order.
func (v *Selection) VisibleNodes() []*agentstate.Node {
	var out []*agentstate.Node
	v.visitVisible(true, func(node *agentstate.Node) { out = append(out, node) })
	return out
}

// TabOrder returns the visible agent IDs in forest order.
func (v *Selection) TabOrder() []string {
	var ids []string
	v.visitVisible(true, func(node *agentstate.Node) { ids = append(ids, node.ID) })
	return ids
}

// VisibleCount counts visible tabs without allocating the tab list.
func (v *Selection) VisibleCount() int {
	var count int
	v.visitVisible(false, func(*agentstate.Node) { count++ })
	return count
}

func (v *Selection) visitVisible(observeHidden bool, yield func(*agentstate.Node)) {
	if v == nil || v.inventory == nil {
		return
	}
	var visit func(*agentstate.Node, bool)
	visit = func(node *agentstate.Node, ancestorsVisible bool) {
		if node == nil {
			return
		}
		choice := v.choice(node)
		visibleFamily := ancestorsVisible && !v.familyHidden(node, choice)
		// When listing tabs, bind saved choices even for hidden descendants.
		// An inventory replacement with the same ID must not inherit that choice.
		if !visibleFamily && (!observeHidden || len(v.remembered) == 0) {
			return
		}
		if visibleFamily && choice != minimizeAgentTab {
			yield(node)
		}
		for _, child := range node.Children {
			visit(child, visibleFamily)
		}
	}
	for _, root := range v.inventory.Orchestrators() {
		visit(root, true)
	}
}

// ForgetSubtree releases shell choices when inventory is explicitly removed.
func (v *Selection) ForgetSubtree(node *agentstate.Node) {
	if v == nil || node == nil {
		return
	}
	if _, chosen := v.choices[node]; chosen {
		delete(v.choices, node)
		v.revision++
	}
	if v.selected == node {
		v.ClearActive()
	}
	for _, child := range node.Children {
		v.ForgetSubtree(child)
	}
}

// Restore reveals and selects the requested agent. Ancestors whose tabs were
// minimized independently and hidden siblings keep their choices.
func (v *Selection) Restore(id string) {
	if v == nil || v.inventory == nil {
		return
	}
	node := v.inventory.Node(id)
	for current := node; current != nil; current = current.Parent {
		if current == node || v.familyHidden(current, v.choice(current)) {
			v.SetHidden(current.ID, false)
		}
	}
	v.SetActive(id)
}

// Minimize hides a tab or its entire family and returns the affected tab IDs.
func (v *Selection) Minimize(id string, family bool) []string {
	if v == nil || v.inventory == nil {
		return nil
	}
	node := v.inventory.Node(id)
	if node == nil {
		return nil
	}
	if family {
		v.setChoice(node, minimizeAgentFamily)
		return SubtreeIDs(node)
	}
	v.setChoice(node, minimizeAgentTab)
	return []string{id}
}

// Archive restores a finished agent's default tab choice without erasing
// explicit minimize choices.
func (v *Selection) Archive(node *agentstate.Node) {
	if v == nil || node == nil {
		return
	}
	if choice := v.choice(node); choice != minimizeAgentFamily && choice != minimizeAgentTab {
		v.setChoice(node, defaultAgentTab)
	}
}

// SubtreeIDs returns the node and its descendants in inventory order.
func SubtreeIDs(root *agentstate.Node) []string {
	if root == nil {
		return nil
	}
	ids := make([]string, 0, 1+len(root.Children))
	var appendTree func(*agentstate.Node)
	appendTree = func(node *agentstate.Node) {
		if node == nil {
			return
		}
		ids = append(ids, node.ID)
		for _, child := range node.Children {
			appendTree(child)
		}
	}
	appendTree(root)
	return ids
}
