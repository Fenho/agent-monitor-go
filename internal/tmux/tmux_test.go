package tmux

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Fenho/agent-monitor-go/internal/agent"
	"github.com/Fenho/agent-monitor-go/internal/state"
)

func TestIsClaudeCmd(t *testing.T) {
	claude := []string{
		"/usr/local/bin/claude",
		"node /Users/x/.claude/local/cli.js --foo",
		"Claude", // case-insensitive
	}
	for _, c := range claude {
		if !isClaudeCmd(c) {
			t.Errorf("isClaudeCmd(%q) = false, want true", c)
		}
	}

	notClaude := []string{
		"node server.js",
		"pnpm dev",
		"agent-monitor",             // this tool itself
		"claude-dashboard",          // the old bash dashboard
		"bash -c claude-state-hook", // a helper, not an agent
		"vim notes.md",
	}
	for _, c := range notClaude {
		if isClaudeCmd(c) {
			t.Errorf("isClaudeCmd(%q) = true, want false", c)
		}
	}
}

func TestClassifyCmd(t *testing.T) {
	cases := []struct {
		cmd  string
		want agent.Kind
	}{
		{"/usr/local/bin/claude", agent.KindClaude},
		{"claude --resume abc", agent.KindClaude},
		{"node /Users/x/.claude/local/cli.js --foo", agent.KindClaude},
		{"/Users/x/.local/share/claude/versions/2.1.334 --resume foo", agent.KindClaude},
		{"Claude", agent.KindClaude},
		{"agy", agent.KindAntigravity},
		{"/Users/x/.local/bin/agy --resume 9b0cc715", agent.KindAntigravity},
		{"antigravity --mode plan", agent.KindAntigravity},
		{"gemini", agent.KindGemini},
		{"/opt/homebrew/bin/gemini --resume", agent.KindGemini},
		{"node /opt/homebrew/bin/gemini --yolo", agent.KindGemini},
		{"node /Users/x/node_modules/@google/gemini-cli/dist/index.js", agent.KindGemini},
		// Non-agents and management subcommands
		{"node server.js", ""},
		{"pnpm dev", ""},
		{"agent-monitor", ""},
		{"claude-dashboard", ""},
		{"bash -c claude-state-hook", ""},
		{"vim notes.md", ""},
		{"vim /Users/x/.gemini/settings.json", ""},
		{"grep agy notes.md", ""},
		{"grep claude foo.txt", ""},
		{"agy --help", ""},
		{"agy conversations list", ""},
		{"agy remote-control status", ""},
		{"gemini mcp list", ""},
		{"claude daemon run", ""},
	}
	for _, tc := range cases {
		if got := classifyCmd(tc.cmd); got != tc.want {
			t.Errorf("classifyCmd(%q) = %q, want %q", tc.cmd, got, tc.want)
		}
	}
}

func TestAgentPIDWalksTreeBFS(t *testing.T) {
	tr := procTree{
		cmd: map[string]string{
			"100": "-zsh",
			"200": "node /Users/x/.claude/cli.js",
			"300": "sleep 5",
			"400": "-zsh",
			"500": "agy",
			"600": "zsh -c claude --version", // child of agy must not shadow agy
		},
		children: map[string][]string{
			"100": {"200"},
			"200": {"300"},
			"400": {"500"},
			"500": {"600"},
		},
	}
	if pid, kind := tr.agentPID("100"); pid != "200" || kind != agent.KindClaude {
		t.Errorf("agentPID(100) = (%q, %q), want (200, claude)", pid, kind)
	}
	if pid, kind := tr.agentPID("300"); pid != "" || kind != "" {
		t.Errorf("agentPID(300) = (%q, %q), want none", pid, kind)
	}
	if pid, kind := tr.agentPID("400"); pid != "500" || kind != agent.KindAntigravity {
		t.Errorf("agentPID(400) = (%q, %q), want (500, antigravity)", pid, kind)
	}
}

func TestParseLsofConversations(t *testing.T) {
	out := "p10713\n" +
		"n/Users/fenho/.gemini/antigravity-cli/settings.json\n" +
		"n/Users/fenho/.gemini/antigravity-cli/conversations/9b0cc715-df1c.db-wal\n" +
		"n/Users/fenho/.gemini/antigravity-cli/conversations/9b0cc715-df1c.db\n" +
		"p20000\n" +
		"n/Users/fenho/.gemini/antigravity-cli/presence/aaaa-bbbb.lock\n" +
		"p30000\n" +
		"n/Users/fenho/.gemini/antigravity-cli/brain/cccc-dddd/.user_uploaded\n"
	got := parseLsofConversations(out)
	if got["10713"] != "9b0cc715-df1c" {
		t.Errorf("10713 = %q, want 9b0cc715-df1c", got["10713"])
	}
	if got["20000"] != "aaaa-bbbb" {
		t.Errorf("20000 = %q, want aaaa-bbbb", got["20000"])
	}
	if got["30000"] != "cccc-dddd" {
		t.Errorf("30000 = %q, want cccc-dddd", got["30000"])
	}
}

func TestParseAgySummaries(t *testing.T) {
	out := "id-1\tIntegrating Antigravity\tCASCADE_RUN_STATUS_RUNNING\nid-2\tFix Bug\tCASCADE_RUN_STATUS_WAITING_FOR_USER\n"
	got := parseAgySummaries(out)
	if got["id-1"].title != "Integrating Antigravity" || got["id-1"].status != "CASCADE_RUN_STATUS_RUNNING" {
		t.Errorf("id-1 = %+v", got["id-1"])
	}
	if got["id-2"].status != "CASCADE_RUN_STATUS_WAITING_FOR_USER" {
		t.Errorf("id-2 = %+v", got["id-2"])
	}
}

func TestPlanModeAndTitle(t *testing.T) {
	if !isPlanMode("foo\n-- INSERT --    plan · Gemini 4 Neon · high\n", agent.KindAntigravity) {
		t.Error("expected Antigravity plan mode")
	}
	if isPlanMode("we should plan · something\nline1\nline2\nline3\nauto · Gemini 4 Neon\n", agent.KindAntigravity) {
		t.Error("unexpected Antigravity plan mode from scrollback")
	}
	if !isPlanMode("footer: Plan Mode active", agent.KindGemini) {
		t.Error("expected Gemini plan mode")
	}
	if got := agentTitle(agent.KindAntigravity, "agy", "whatever", "My Conv"); got != "My Conv" {
		t.Errorf("title = %q, want My Conv", got)
	}
	if got := agentTitle(agent.KindAntigravity, "agy", "whatever", ""); got != "whatever" {
		t.Errorf("fallback title = %q, want whatever", got)
	}
}

func TestResumeLoadAndCommands(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "resume")
	data := "proj\t0\t0\t%1\tsess-1\t/tmp/a\t1000\n" +
		"proj\t0\t1\t%2\tsess-2\t/tmp/b\t2000\tantigravity\n" +
		"proj\t1\t0\t%3\t\t/tmp/c\t3000\tgemini\n"
	if err := os.WriteFile(p, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
	es, err := loadResume(p)
	if err != nil || len(es) != 3 {
		t.Fatalf("loadResume = %v, %v", es, err)
	}
	if es[0].kind != agent.KindClaude || es[1].kind != agent.KindAntigravity || es[2].kind != agent.KindGemini {
		t.Fatalf("kinds = %v %v %v", es[0].kind, es[1].kind, es[2].kind)
	}
	if got := resumeCommand(agent.KindAntigravity, "/tmp/b", "sess-2"); got != "cd '/tmp/b' && agy --resume 'sess-2'" {
		t.Errorf("agy resume = %q", got)
	}
	if got := resumeCommand(agent.KindAntigravity, "/tmp/b", ""); got != "cd '/tmp/b' && agy --continue" {
		t.Errorf("agy continue = %q", got)
	}
	if got := resumeCommand(agent.KindGemini, "/tmp/c", ""); got != "cd '/tmp/c' && gemini --resume" {
		t.Errorf("gemini resume = %q", got)
	}
	if got := resumeCommand(agent.KindClaude, "/tmp/a", "sess-1"); got != "cd '/tmp/a' && claude --resume 'sess-1'" {
		t.Errorf("claude resume = %q", got)
	}
}

func TestHandleHookClaudeAndAntigravity(t *testing.T) {
	dir := t.TempDir()
	now := func() time.Time { return time.Unix(1_700_000_000, 0) }
	hidden := func(string) bool { return false }
	visible := func(string) bool { return true }

	// Claude Stop in background pane -> Done
	resp, err := handleHookWith(dir, "", strings.NewReader(`{"hook_event_name":"Stop","session_id":"s1"}`), "%48", hidden, now)
	if err != nil || resp != "{}" {
		t.Fatalf("claude Stop = (%q, %v)", resp, err)
	}
	if st, _ := state.Read(dir, "48"); st != state.Done {
		t.Fatalf("claude Stop hidden = %v, want Done", st)
	}

	// Claude Notification idle_prompt should NOT overwrite Done with Waiting
	_, _ = handleHookWith(dir, "", strings.NewReader(`{"hook_event_name":"Notification","notification_type":"idle_prompt"}`), "%48", hidden, now)
	if st, _ := state.Read(dir, "48"); st != state.Done {
		t.Fatalf("idle_prompt overwrote Done: %v", st)
	}

	// Claude Notification permission_prompt -> Waiting
	_, _ = handleHookWith(dir, "", strings.NewReader(`{"hook_event_name":"Notification","notification_type":"permission_prompt"}`), "%48", hidden, now)
	if st, _ := state.Read(dir, "48"); st != state.Waiting {
		t.Fatalf("permission_prompt = %v, want Waiting", st)
	}

	// Claude PreToolUse AskUserQuestion -> Waiting; PostToolUse -> Thinking
	_, _ = handleHookWith(dir, "", strings.NewReader(`{"hook_event_name":"PreToolUse","tool_name":"AskUserQuestion"}`), "%48", hidden, now)
	if st, _ := state.Read(dir, "48"); st != state.Waiting {
		t.Fatalf("claude AskUserQuestion = %v, want Waiting", st)
	}
	_, _ = handleHookWith(dir, "", strings.NewReader(`{"hook_event_name":"PostToolUse","tool_name":"AskUserQuestion"}`), "%48", hidden, now)
	if st, _ := state.Read(dir, "48"); st != state.Thinking {
		t.Fatalf("claude PostToolUse = %v, want Thinking", st)
	}

	// Claude Stop while pane is visible -> Idle (already seen)
	_, _ = handleHookWith(dir, "", strings.NewReader(`{"hook_event_name":"Stop"}`), "%48", visible, now)
	if st, _ := state.Read(dir, "48"); st != state.Idle {
		t.Fatalf("claude Stop visible = %v, want Idle", st)
	}

	// Antigravity PreInvocation -> Thinking (written under both pane and conversationId)
	_, _ = handleHookWith(dir, "", strings.NewReader(`{"hookEventName":"PreInvocation","conversationId":"agy-uuid"}`), "%68", hidden, now)
	if st, _ := state.Read(dir, "68"); st != state.Thinking {
		t.Fatalf("agy PreInvocation pane = %v, want Thinking", st)
	}
	if st, _ := state.Read(dir, "agy-uuid"); st != state.Thinking {
		t.Fatalf("agy PreInvocation conv = %v, want Thinking", st)
	}

	// Antigravity PreToolUse ask_question -> Waiting and returns {"decision":"allow"}
	resp, err = handleHookWith(dir, "", strings.NewReader(`{"hookEventName":"PreToolUse","conversationId":"agy-uuid","toolCall":{"name":"ask_question"}}`), "%68", hidden, now)
	if err != nil || resp != `{"decision":"allow"}` {
		t.Fatalf("agy PreToolUse = (%q, %v), want allow", resp, err)
	}
	if st, _ := state.Read(dir, "agy-uuid"); st != state.Waiting {
		t.Fatalf("agy ask_question = %v, want Waiting", st)
	}

	// Antigravity Stop without TMUX_PANE -> Done under conversationId
	_, _ = handleHookWith(dir, "", strings.NewReader(`{"hookEventName":"Stop","conversationId":"agy-uuid","terminationReason":"NO_TOOL_CALL"}`), "", hidden, now)
	if st, _ := state.Read(dir, "agy-uuid"); st != state.Done {
		t.Fatalf("agy Stop = %v, want Done", st)
	}

	// Antigravity Stop on USER_CANCELED -> Idle
	_, _ = handleHookWith(dir, "", strings.NewReader(`{"hookEventName":"Stop","conversationId":"agy-uuid","terminationReason":"USER_CANCELED"}`), "", hidden, now)
	if st, _ := state.Read(dir, "agy-uuid"); st != state.Idle {
		t.Fatalf("agy Stop USER_CANCELED = %v, want Idle", st)
	}
}
