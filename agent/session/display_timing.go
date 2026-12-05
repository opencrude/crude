package session

import (
	"maps"
	"time"

	"crude/agent/provider"
	"crude/agent/sessiondb"
	"crude/agent/turnloop"
)

// observeDisplay records only the first public appearance of a row. Later
// tokens and tool completion update its contents, not its place in the chat.
func (s *recoveryRunState) observeDisplay(event turnloop.AgentEvent) {
	var id, role string
	switch event.Type {
	case "stream_token":
		id, role = event.ResponseMessageID, "text"
	case "thinking":
		id, role = event.ResponseMessageID, "thinking"
	case "tool_call_streaming", "tool_call", "tool_progress", "tool_result":
		data, _ := event.Data.(map[string]any)
		name, _ := data["name"].(string)
		if name == "" || name == "reply" && event.Type != "tool_result" {
			return
		}
		wireID, _ := data["tool_id"].(string)
		internalID, _ := data["internal_id"].(string)
		id, role = toolCallKey(wireID, internalID), "tool"
	default:
		return
	}
	if id == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	got := s.displayTimes[id]
	now := func() int64 { return time.Now().UnixNano() }
	switch role {
	case "text":
		if got.Text != 0 {
			return
		}
		got.Text = now()
	case "thinking":
		if got.Thinking != 0 {
			return
		}
		got.Thinking = now()
	case "tool":
		if got.Tool != 0 {
			return
		}
		got.Tool = now()
	}
	if s.displayTimes == nil {
		s.displayTimes = make(map[string]sessiondb.DisplayTimes)
	}
	s.displayTimes[id] = got
}

func displayTimeFor(times map[string]sessiondb.DisplayTimes, message provider.ChatMessage) sessiondb.DisplayTimes {
	if message.Role == "tool" {
		return times[toolResultKey(message)]
	}
	return times[message.InternalID]
}

func (s *recoveryRunState) displayTime(message provider.ChatMessage) sessiondb.DisplayTimes {
	if s == nil {
		return sessiondb.DisplayTimes{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return displayTimeFor(s.displayTimes, message)
}

func (s *recoveryRunState) copyDisplayTimes() map[string]sessiondb.DisplayTimes {
	s.mu.Lock()
	defer s.mu.Unlock()
	return maps.Clone(s.displayTimes)
}

func atAppearance(stamp int64, fallback time.Time) time.Time {
	if stamp != 0 {
		return time.Unix(0, stamp)
	}
	return fallback
}
