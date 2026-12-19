package tmux

import (
	"testing"

	"github.com/Fenho/agent-monitor-go/internal/agent"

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
	// Detached jobs belong to no session, even when one folder matches one session.
	if len(detached) != 2 || detached[0].Session != "" || detached[0].SessionKey != "" || detached[0].PaneID != "" ||
		detached[0].Label != "bg Detached" || detached[0].State != state.Thinking || detached[0].Path != "/notes" || detached[1].Label != "bg ghi" {
		t.Fatalf("detached = %+v", detached)
	}
}

// A detached job has no session: Enter attaches it in the dashboard's own.
func TestOpenDetachedBackgroundInCurrentSession(t *testing.T) {
	f := newFake(t)
	t.Setenv("TMUX_PANE", "%3")
	f.on("tmux", "display-message -p -t %3 #{session_name}", "here", "new-window", "%8")
	if _, err := OpenClaudeBackground(agent.Agent{Background: true, Path: "/w", SessionID: "sid"}); err != nil {
		t.Fatal(err)
	}
	f.want("tmux", [][]string{
		a("display-message", "-p", "-t", "%3", "#{session_name}"),
		a("new-window", "-d", "-P", "-F", "#{pane_id}", "-t", "=here:", "-n", "claude-bg", "-c", "/w", "claude", "attach", "--", "sid"),
		a("switch-client", "-t", "%8"), a("select-window", "-t", "%8"), a("select-pane", "-t", "%8"),
	}, false)
}
