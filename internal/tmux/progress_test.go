package tmux

import (
	"strings"
	"testing"
	"time"

	"github.com/Fenho/agent-monitor-go/internal/agent"
)

func TestProgressCallerAndAnswer(t *testing.T) {
	old, search := mux, codexSearch
	defer func() { mux = old; codexSearch = search }()
	for _, kind := range []agent.Kind{agent.KindClaude, agent.KindCodex, agent.KindAntigravity} {
		t.Run(string(kind), func(t *testing.T) {
			m := &fakeMux{name: "rex"}
			Use(m)
			t.Setenv("CODEX_THREAD_ID", "")
			t.Setenv("REX_BLOCK", "block:sample")
			root := t.TempDir()
			pane, err := CallerPane()
			if err != nil {
				t.Fatal(err)
			}
			call := func(args ...string) string {
				out, err := Progress(root+"/scorecard.md", root, pane, args)
				if err != nil {
					t.Fatal(err)
				}
				return out
			}
			call("goal", "Publish")
			call("waiting", "me")
			time.Sleep(10 * time.Millisecond)
			hook := func(body string) {
				_, err := handleHookWith(root, "", strings.NewReader(body), "%1", func(string) bool { return false }, time.Now)
				if err != nil {
					t.Fatal(err)
				}
			}
			hook(`{"hook_event_name":"PostToolUse"}`)
			if !strings.Contains(call(), "Waiting: me") {
				t.Fatal("tool cleared wait")
			}
			if kind == agent.KindAntigravity {
				hook(`{"hookEventName":"Stop"}`)
				hook(`{"hookEventName":"PreInvocation","invocationNum":0}`)
			} else {
				hook(`{"hook_event_name":"UserPromptSubmit"}`)
			}
			hook(`{"hook_event_name":"Stop"}`)
			if out := call(); strings.Contains(out, "Waiting: me") || !strings.Contains(out, "Publish") {
				t.Fatal(out)
			}
		})
	}
}

func TestProgressCodexSkipsStaleTitle(t *testing.T) {
	f := newFake(t)
	old, search := mux, codexSearch
	defer func() { mux = old; codexSearch = search }()
	SearchCodex(NewTmux())
	thread := "01a20000-2222-7333-8444-555555555555"
	t.Setenv("CODEX_THREAD_ID", thread)
	t.Setenv("TMUX_PANE", "%1")
	f.on("tmux", "list-panes -a", "%1\\t"+thread+"\\n%2\\t"+thread,
		"display-message -p -t %1", "/dev/stale",
		"display-message -p -t %2 #{pane_tty}", "/dev/live",
		"display-message -p -t %2 #{session_name}", "sample",
		"list-panes -s", "%2", "list-sessions", "$1\\t\\tsample")
	f.on("ps", "-o pid=,pgid=,tpgid=,command= -t stale", "10 10 10 sh", "-o", "11 11 11 codex")
	id, err := CallerPane()
	if err != nil || id != "%2" {
		t.Fatal(id, err)
	}
	root := t.TempDir()
	out, err := Progress(root+"/scorecard.md", root, id, []string{"goal", "check"})
	if err != nil || !strings.Contains(out, "sample  Goal: check") {
		t.Fatal(out, err)
	}
}

func TestAgySecondInvocationKeepsWait(t *testing.T) {
	old := mux
	defer func() { mux = old }()
	Use(&fakeMux{name: "rex"})
	dir := t.TempDir()
	hook := func(body string) {
		if _, err := handleHookWith(dir, "", strings.NewReader(body), "%1", func(string) bool { return false }, time.Now); err != nil {
			t.Fatal(err)
		}
	}
	call := func(args ...string) string {
		out, err := Progress(dir+"/scorecard.md", dir, "%1", args)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	hook(`{"hookEventName":"PreInvocation","invocationNum":0}`)
	call("waiting", "me")
	time.Sleep(10 * time.Millisecond)
	hook(`{"hookEventName":"PostToolUse"}`)
	hook(`{"hookEventName":"PreInvocation","invocationNum":1}`)
	hook(`{"hookEventName":"PreInvocation"}`)
	hook(`{"hookEventName":"PreInvocation","invocationNum":0,"rootConversationId":"parent","conversationId":"child"}`)
	hook(`{"hookEventName":"Stop"}`)
	if out := call(); !strings.Contains(out, "Waiting: me") {
		t.Fatal(out)
	}
	hook(`{"hookEventName":"PreInvocation","invocationNum":0}`)
	if out := call(); strings.Contains(out, "Waiting: me") {
		t.Fatal(out)
	}
}

func TestCodexHookFallback(t *testing.T) {
	f := newFake(t)
	old, search := mux, codexSearch
	defer func() { mux = old; codexSearch = search }()
	Use(NewTmux())
	SearchCodex(mux)
	thread := "01a20000-2222-7333-8444-555555555555"
	other := "01a20000-1111-7333-8444-555555555555"
	f.on("tmux", "list-panes -a -F #{pane_id} ", "%3 33 "+other,
		"list-panes -a", "%1\\t"+thread+"\\n%2\\tstarting",
		"display-message -p -t %1", "/dev/stale",
		"display-message -p -t %4 #{pane_title}", other,
		"display-message", "/dev/live")
	f.on("ps", "-o pid=,pgid=,tpgid=,command= -t stale", "10 10 10 sh", "-o", "33 33 33 codex")
	for _, tc := range []struct{ id, env, want string }{{thread, "%1", ""}, {thread, "%2", "%2"}, {"", "%2", "%2"}, {thread, "%3", ""}, {thread, "%4", ""}} {
		if got := CodexHookPane(tc.id, tc.env); got != tc.want {
			t.Errorf("%+v got %q", tc, got)
		}
	}
}
