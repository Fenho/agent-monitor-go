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
				hook(`{"hookEventName":"PreInvocation"}`)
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
