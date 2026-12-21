package tmux

import (
	"strings"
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
		{ID: "def01234", SessionID: "def-full", Kind: "background", CWD: "/notes", Name: "Detached", State: "running"},
		{ID: "abcd5678", SessionID: "ghi-full", Kind: "background", CWD: "/shared"},
		{ID: "jkl", SessionID: "jkl-full", Kind: "interactive", CWD: "/notes"},
	}
	client := claudeAttachment("/usr/local/bin/claude attach -- abc")
	attached, detached := placeClaudeBackgrounds(jobs, panes, map[string]string{"%59": client})
	if len(attached) != 1 || attached["%59"].SessionID != "abc-full" {
		t.Fatalf("attached = %+v", attached)
	}
	// Detached jobs belong to no session, even when one folder matches one session.
	if len(detached) != 2 || detached[0].Session != "" || detached[0].SessionKey != "" || detached[0].PaneID != "" ||
		detached[0].Label != "bg Detached" || detached[0].State != state.Thinking || detached[0].Path != "/notes" || detached[1].Label != "bg abcd5678" {
		t.Fatalf("detached = %+v", detached)
	}
}

// A detached job has no session: Enter attaches it in the dashboard's own.
func TestOpenDetachedBackgroundInCurrentSession(t *testing.T) {
	f := newFake(t)
	t.Setenv("TMUX_PANE", "%3")
	f.on("tmux", "display-message -p -t %3 #{session_name}", "here", "new-window", "%8")
	_, cards := placeClaudeBackgrounds([]claudeBackground{{Kind: "background", ID: "abcd1234", SessionID: "sid", CWD: "/w"}}, nil, nil)
	if _, err := OpenClaudeBackground(cards[0]); err != nil {
		t.Fatal(err)
	}
	f.want("tmux", [][]string{
		a("display-message", "-p", "-t", "%3", "#{session_name}"),
		a("new-window", "-d", "-P", "-F", "#{pane_id}", "-t", "=here:", "-n", "claude-bg", "-c", "/w", "claude", "attach", "abcd1234"),
		a("switch-client", "-t", "%8"), a("select-window", "-t", "%8"), a("select-pane", "-t", "%8"),
	}, false)
}

func TestClaudeAttachmentSuppressesDetachedCard(t *testing.T) {
	job := claudeBackground{ID: "abcd1234", SessionID: "12345678-1234-4321-8123-123456789abc", Kind: "background"}
	for _, arg := range []string{job.ID, "-- " + job.ID, job.SessionID, "-- " + job.SessionID} {
		client := claudeAttachment("claude attach " + arg)
		attached, cards := placeClaudeBackgrounds([]claudeBackground{job}, []pane{{id: "%1"}}, map[string]string{"%1": client})
		if attached["%1"] != job || len(cards) != 0 {
			t.Errorf("attach %s: attached = %v, detached = %v", arg, attached, cards)
		}
	}
}

func TestInvalidBackgroundIDNeverOpensWindow(t *testing.T) {
	f := newFake(t)
	for _, id := range []string{"", "abcd", "abcdef123", "--foobar", "1234567g"} {
		_, cards := placeClaudeBackgrounds([]claudeBackground{{Kind: "background", ID: id, SessionID: "sid"}}, []pane{{id: "%1"}}, nil)
		if len(cards) != 1 {
			t.Fatalf("missing card for %q", id)
		}
		if !strings.Contains(cards[0].Label, "invalid job ID") {
			t.Errorf("no warning on %q", cards[0].Label)
		}
		if _, err := OpenClaudeBackground(cards[0]); err == nil {
			t.Errorf("accepted %q", id)
		}
	}
	if calls := f.calls("tmux"); len(calls) != 0 {
		t.Errorf("unexpected tmux calls: %v", calls)
	}
}
