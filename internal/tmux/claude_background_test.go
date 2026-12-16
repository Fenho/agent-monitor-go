package tmux

import (
	"testing"

	"github.com/Fenho/agent-monitor-go/internal/state"
)

func TestPlaceClaudeBackgrounds(t *testing.T) {
	panes := []pane{
		{id: "%59", session: "videos", sessionKey: "videos", path: "/notes"},
		{id: "%60", session: "videos", sessionKey: "videos", path: "/notes"},
		{id: "%71", session: "other", sessionKey: "other", path: "/shared"},
		{id: "%72", session: "third", sessionKey: "third", path: "/shared"},
	}
	jobs := []claudeBackground{
		{ID: "abc", SessionID: "abc-full", Kind: "background", CWD: "/notes", Name: "Attached", State: "blocked"},
		{ID: "def", SessionID: "def-full", Kind: "background", CWD: "/notes", Name: "Detached", State: "running"},
		{ID: "ghi", SessionID: "ghi-full", Kind: "background", CWD: "/shared"},
		{ID: "jkl", SessionID: "jkl-full", Kind: "interactive", CWD: "/notes"},
	}
	client := claudeAttachment("/usr/local/bin/claude attach -- abc")
	attached, detached := placeClaudeBackgrounds(jobs, panes, map[string]string{"%59": client})
	if len(attached) != 1 || attached["%59"].SessionID != "abc-full" {
		t.Fatalf("attached = %+v", attached)
	}
	if len(detached) != 1 || detached[0].Session != "videos" || detached[0].PaneID != "" ||
		detached[0].Label != "bg Detached" || detached[0].State != state.Thinking {
		t.Fatalf("detached = %+v", detached)
	}
}
