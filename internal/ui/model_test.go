package ui

import (
	"testing"

	"github.com/Fenho/agent-monitor-go/internal/agent"
)

func TestCursorReachesFreeSessions(t *testing.T) {
	m := Model{
		quests: []agent.Quest{{Session: "a", Agents: []agent.Agent{{}, {}}}},
		free:   []string{"x", "y"},
	}
	m.card, m.row = 0, 1
	m.card++ // move right, onto the first free session
	m.clamp()
	if s, ok := m.selectedFree(); !ok || s != "x" || m.row != 0 || m.selectedAgent() != nil {
		t.Fatalf("got %q %v row=%d", s, ok, m.row)
	}
	m.card = 99 // past the end clamps to the last free session
	m.clamp()
	if s, _ := m.selectedFree(); s != "y" {
		t.Fatalf("got %q", s)
	}
}
