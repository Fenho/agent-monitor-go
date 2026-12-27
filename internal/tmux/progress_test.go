package tmux

import (
	"github.com/Fenho/agent-monitor-go/internal/state"
	"slices"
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
				out, err := Progress(root+"/scorecard.md", pane, args)
				if err != nil {
					t.Fatal(err)
				}
				return out
			}
			call("goal", "Publish")
			call("waiting", "me")

			hook := func(body string) {
				_, err := handleHookWith(root, root+"/rex", "", strings.NewReader(body), "%1", func(string) bool { return false }, time.Now)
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
	f.on("tmux", "list-panes -a", "%1\\t0\\t\\t"+thread+"\\n%2\\t0\\t\\t"+thread,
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
	out, err := Progress(root+"/scorecard.md", id, []string{"goal", "check"})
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
		if _, err := handleHookWith(dir, dir+"/rex", "", strings.NewReader(body), "%1", func(string) bool { return false }, time.Now); err != nil {
			t.Fatal(err)
		}
	}
	call := func(args ...string) string {
		out, err := Progress(dir+"/scorecard.md", "%1", args)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	hook(`{"hookEventName":"PreInvocation","invocationNum":0}`)
	call("waiting", "me")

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
	f.on("tmux", "list-panes -a", "%1\\t0\\t\\t"+thread+"\\n%2\\t0\\t\\tstarting\\n%3\\t0\\t33 "+other+"\\tstarting\\n%4\\t0\\t\\t"+other+"\\n%5\\t0\\t33 "+thread+"\\t\\n%6\\t0\\t22 "+thread+"\\tstarting",
		"display-message -p -t %1", "/dev/stale", "display-message", "/dev/live")
	f.on("ps", "-o pid=,pgid=,tpgid=,command= -t stale", "10 10 10 sh", "-o", "33 33 33 codex")
	for _, tc := range []struct{ id, env, want string }{{thread, "%1", ""}, {thread, "%2", ""}, {"", "%2", ""}, {thread, "%3", ""}, {thread, "%4", ""}, {thread, "%5", "%5"}, {thread, "%6", ""}} {
		if got := CodexHookPane(tc.id, tc.env); got != tc.want {
			t.Errorf("%+v got %q", tc, got)
		}
	}
}

func TestCodexLiveTitleWinsOverOldBinding(t *testing.T) {
	f := newFake(t)
	old, search := mux, codexSearch
	defer func() { mux = old; codexSearch = search }()
	Use(NewTmux())
	SearchCodex(mux)
	thread := "01a20000-2222-7333-8444-555555555555"
	f.on("tmux", "list-panes -a", "%1\\t1\\t\\t"+thread+"\\n%2\\t0\\t33 other\\t"+thread+"\\n%3\\t0\\t45 old\\t"+thread, "display-message", "/dev/live")
	f.on("ps", "-o", "33 33 33 codex")
	if got := ThreadPane(thread); got != "%2" {
		t.Fatal(got)
	}
	if got := CodexHookPane("", "%1"); got != "" {
		t.Fatal(got)
	}
}

func TestAnswerSurvivesPaneClosure(t *testing.T) {
	old := mux
	defer func() { mux = old }()
	Use(&fakeMux{name: "rex"})
	root := t.TempDir()
	if _, err := Progress(root+"/scorecard.md", "block:answer", []string{"waiting", "me"}); err != nil {
		t.Fatal(err)
	}
	if _, err := HandleHook(root, root+"/rex", "", strings.NewReader(`{"hook_event_name":"UserPromptSubmit"}`), "block:answer"); err != nil {
		t.Fatal(err)
	}
	notes, err := ProgressNotes(root, []agent.Project{{Session: "proj", SessionKey: "proj"}}, nil, time.Time{})
	if err != nil || notes["proj"].Updated.IsZero() || notes["proj"].Waiting != "" {
		t.Fatal(notes, err)
	}
}

func TestCodexThreadChangeSameProcess(t *testing.T) {
	f := newFake(t)
	old, search := mux, codexSearch
	defer func() { mux = old; codexSearch = search }()
	Use(NewTmux())
	SearchCodex(mux)
	root := t.TempDir()
	first := "01a20000-1111-7333-8444-555555555555"
	second := "01a20000-2222-7333-8444-555555555555"
	f.on("ps", "-o", "33 33 33 codex", "-axo", "33 1 codex")
	t.Setenv("TMUX_PANE", "%9")
	for _, change := range [][2]string{{first, second}, {second, first}} {
		previous, thread := change[0], change[1]
		t.Setenv("CODEX_THREAD_ID", thread)
		f.on("tmux", "list-panes -a", "%2\\t0\\t33 "+previous+"\\t"+thread+"\\n%9\\t0\\t\\tstarting",
			"display-message -p -t %2 #{pane_tty}", "/dev/live",
			"display-message -p -t %2 #{pane_pid}", "33",
			"display-message -p -t %2 #{session_name}", "sample",
			"list-panes -s", "%2", "list-sessions", "$1\\t\\tsample")
		pane := CodexHookPane(thread, "%9")
		if pane != "%2" {
			t.Fatal("hook", pane)
		}
		if _, err := HandleHook(root, root, "codex", strings.NewReader(`{"hook_event_name":"SessionStart","session_id":"`+thread+`"}`), pane); err != nil {
			t.Fatal(err)
		}
		if !slices.ContainsFunc(f.calls("tmux"), func(args []string) bool {
			return slices.Equal(args, []string{"set-option", "-p", "-t", "%2", "@agent-monitor-codex-session", "33 " + thread})
		}) {
			t.Fatal("did not rebind")
		}
		if st, _ := state.Read(root, "2"); st != state.Idle {
			t.Fatal(st)
		}
		caller, err := CallerPane()
		if err != nil || caller != pane {
			t.Fatal(caller, err)
		}
		if _, err = Report(root, caller, "done", "shipped"); err != nil {
			t.Fatal(err)
		}
		if role, err := Role(root, caller); err != nil || role != "worker" {
			t.Fatal(role, err)
		}
		if out, err := Progress(root+"/scorecard.md", caller, []string{"goal", "Publish"}); err != nil || !strings.Contains(out, "sample  Goal: Publish") {
			t.Fatal(out, err)
		}
	}
}

func TestHookWritesStateBeforeProgressLock(t *testing.T) {
	old := mux
	defer func() { mux = old }()
	Use(&fakeMux{name: "rex"})
	root := t.TempDir()
	done := make(chan error, 1)
	err := agent.WithProgress(root, func(*agent.Book) error {
		go func() {
			_, err := HandleHook(root, root+"/rex", "", strings.NewReader(`{"hookEventName":"PreInvocation","invocationNum":0}`), "block:answer")
			done <- err
		}()
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if st, _ := state.Read(root, "block:answer"); st == state.Thinking {
				return nil
			}
			time.Sleep(time.Millisecond)
		}
		t.Error("state blocked on progress lock")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
