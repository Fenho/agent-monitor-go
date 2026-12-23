package tmux

import (
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Fenho/agent-monitor-go/internal/agent"
	"github.com/Fenho/agent-monitor-go/internal/state"
)

func TestIsClaudeCmd(t *testing.T) {
	claude := []string{
		"/usr/local/bin/claude",
		"node /Users/me/.claude/local/cli.js --foo",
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
		{"node /Users/me/.claude/local/cli.js --foo", agent.KindClaude},
		{"/Users/me/.local/share/claude/versions/2.1.334 --resume foo", agent.KindClaude},
		{"Claude", agent.KindClaude},
		{"agy", agent.KindAntigravity},
		{"/Users/me/.local/bin/agy --resume abcd1234", agent.KindAntigravity},
		{"antigravity --mode plan", agent.KindAntigravity},
		{"gemini", agent.KindGemini},
		{"/opt/homebrew/bin/gemini --resume", agent.KindGemini},
		{"node /opt/homebrew/bin/gemini --yolo", agent.KindGemini},
		{"node /Users/me/node_modules/@google/gemini-cli/dist/index.js", agent.KindGemini},
		{"codex resume session-id", agent.KindCodex},
		{"/opt/codex-aarch64-apple-darwin", agent.KindCodex},
		{"node /opt/node_modules/@openai/codex/bin/codex.js --model gpt -- exec prompt", agent.KindCodex},
		{"codex -c profile=work mcp list", ""},
		{"codex app-server", ""},
		{"codex exec", ""},
		{"codex -V", ""},
		// Dispatched workers carry their prompt, which names agent-monitor.
		{"claude --permission-mode auto -n BUG-10 /full-auto BUG-10\\012- Done: run `/x/agent-monitor report done`", agent.KindClaude},
		{"agy --mode auto -i do it, then run /x/agent-monitor report done", agent.KindAntigravity},
		{"node /x/agent-monitor.js", ""},
		// Non-agents and management subcommands
		{"node server.js", ""},
		{"pnpm dev", ""},
		{"agent-monitor", ""},
		{"claude-dashboard", ""},
		{"bash -c claude-state-hook", ""},
		{"vim notes.md", ""},
		{"vim /Users/me/.gemini/settings.json", ""},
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
			"200": "node /Users/me/.claude/cli.js",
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
		"n/Users/me/.gemini/antigravity-cli/settings.json\n" +
		"n/Users/me/.gemini/antigravity-cli/conversations/abcd1234-df1c.db-wal\n" +
		"n/Users/me/.gemini/antigravity-cli/conversations/abcd1234-df1c.db\n" +
		"p20000\n" +
		"n/Users/me/.gemini/antigravity-cli/presence/aaaa-bbbb.lock\n" +
		"p30000\n" +
		"n/Users/me/.gemini/antigravity-cli/brain/cccc-dddd/.user_uploaded\n"
	got := parseLsofConversations(out)
	if got["10713"] != "abcd1234-df1c" {
		t.Errorf("10713 = %q, want abcd1234-df1c", got["10713"])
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

func TestAgentTitle(t *testing.T) {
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
	if got := resumeCommand(agent.KindAntigravity, "/tmp/b", "sess-2"); got != "cd '/tmp/b' && agy --remote-control --resume 'sess-2'" {
		t.Errorf("agy resume = %q", got)
	}
	if got := resumeCommand(agent.KindAntigravity, "/tmp/b", ""); got != "cd '/tmp/b' && agy --remote-control --continue" {
		t.Errorf("agy continue = %q", got)
	}
	if got := resumeCommand(agent.KindGemini, "/tmp/c", ""); got != "cd '/tmp/c' && gemini --resume" {
		t.Errorf("gemini resume = %q", got)
	}
	if got := resumeCommand(agent.KindCodex, "/tmp/a b", "codex-session"); got != "cd '/tmp/a b' && codex resume -- 'codex-session'" {
		t.Errorf("codex resume = %q", got)
	}
	if got := resumeCommand(agent.KindCodex, "/tmp/a", ""); got != "" {
		t.Errorf("codex resume without an ID = %q", got)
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

func TestWorkerCommandAndProtocol(t *testing.T) {
	for _, c := range []struct {
		w    Worker
		want string // empty: must fail
	}{
		{Worker{CLI: "claude"}, `claude --permission-mode auto -n 'fix-it' "$(cat '/p.md')"`},
		{Worker{CLI: "claude", Model: "haiku"}, `claude --permission-mode auto -n 'fix-it' --model haiku "$(cat '/p.md')"`},
		{Worker{CLI: "claude", MCP: []string{"tracker", "db_2"}}, `claude --permission-mode auto -n 'fix-it' --settings '{"enabledMcpjsonServers":["tracker","db_2"]}' "$(cat '/p.md')"`},
		{Worker{CLI: "claude", Model: "opus", MCP: []string{"v"}}, `claude --permission-mode auto -n 'fix-it' --model opus --settings '{"enabledMcpjsonServers":["v"]}' "$(cat '/p.md')"`},
		{Worker{}, `command agy --mode auto -i "$(cat '/p.md')"`},
		{Worker{CLI: "agy"}, `command agy --mode auto -i "$(cat '/p.md')"`},
		{Worker{CLI: "agy", Model: "gemini-4-neon-low"}, `command agy --mode auto --model gemini-4-neon-low -i "$(cat '/p.md')"`},
		{Worker{CLI: "agy", Model: "m", TrustDir: "/w/a b"}, `command agy --mode auto --model m --settings '{"trustedWorkspaces":["/w/a b"]}' -i "$(cat '/p.md')"`},
		{Worker{CLI: "agy", MCP: []string{"v"}}, ""},
		{Worker{CLI: "codex"}, `codex -- "$(cat '/p.md')"`},
		{Worker{CLI: "codex", Model: "gpt-5"}, `codex --model gpt-5 -- "$(cat '/p.md')"`},
		{Worker{CLI: "codex", MCP: []string{"v"}}, ""},
		{Worker{CLI: "claude", MCP: []string{`x"]}' ; rm -rf ~ '`}}, ""},
		{Worker{CLI: "claude", Model: "a b; rm"}, ""},
		{Worker{CLI: "agy", Model: "$(x)"}, ""},
		{Worker{CLI: "agy", Type: "a|b"}, ""},
	} {
		got, err := workerCommand("fix-it", "/p.md", c.w)
		if (err != nil) != (c.want == "") || got != c.want {
			t.Errorf("workerCommand(%+v) = %q, %v; want %q", c.w, got, err, c.want)
		}
	}
	if _, err := workerCommand("x", "/data/it's/p.md", Worker{CLI: "claude"}); err == nil {
		t.Error("single quote in the prompt path should be rejected")
	}
	p := workerProtocol("/bin/am", "fix-it", "")
	for _, want := range []string{
		"worker for task fix-it, launched by this project's orchestrator into tmux window fix-it.",
		"`/bin/am report done \"<one line: what is done and where the proof is>\"`",
		"`/bin/am report blocked \"<what you need>\"` and wait.",
	} {
		if !strings.Contains(p, want) {
			t.Errorf("protocol missing %q:\n%s", want, p)
		}
	}
	if strings.Contains(p, "%") {
		t.Errorf("unfilled placeholder:\n%s", p)
	}
}

func TestDispatchAndReportRejectBadInput(t *testing.T) {
	for _, c := range [][3]string{{"", "w", "p"}, {"%1", " ", "p"}, {"%1", "w", " \n"}} {
		if _, err := Dispatch(t.TempDir(), c[0], c[1], "", c[2], Worker{}); err == nil {
			t.Errorf("Dispatch%q should fail", c)
		}
	}
	for _, c := range [][3]string{{"", "done", "m"}, {"%1", "finished", "m"}, {"%1", "done", " "}} {
		if _, err := Report(t.TempDir(), c[0], c[1], c[2]); err == nil {
			t.Errorf("Report%q should fail", c)
		}
	}
}

func TestAgyTrust(t *testing.T) {
	trusted := []string{"/Users/me/documents/app", "/Users/me/Documents/other"}
	for _, c := range []struct {
		name, dir, common string
		want              bool
	}{
		{"worktree of trusted repo", "/Users/me/wt/a", "/Users/me/Documents/other/.git", true},
		{"untrusted repo", "/Users/me/wt/a", "/Users/me/Documents/nope/.git", false},
		{"dir already trusted", "/Users/me/Documents/other", "/Users/me/Documents/other/.git", false},
		{"different case", "/Users/me/wt/a", "/Users/me/Documents/App/.git", true},
		{"single quote", "/Users/me/wt/it's", "/Users/me/Documents/other/.git", false},
		{"double quote", "/Users/me/wt/a\"b", "/Users/me/Documents/other/.git", false},
		{"backslash", "/Users/me/wt/a\\b", "/Users/me/Documents/other/.git", false},
		{"control char", "/Users/me/wt/a\nb", "/Users/me/Documents/other/.git", false},
		{"bare repo", "/Users/me/wt/a", "/Users/me/Documents/other.git", false},
	} {
		if got := agyTrust(c.dir, c.common, trusted); got != c.want {
			t.Errorf("%s: agyTrust = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestCodexHookTransitions(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range []struct {
		payload string
		want    state.State
	}{
		{`{"hook_event_name":"UserPromptSubmit"}`, state.Thinking},
		{`{"hook_event_name":"PermissionRequest"}`, state.Waiting},
		{`{"hook_event_name":"PostToolUse"}`, state.Thinking},
		{`{"hook_event_name":"Stop"}`, state.Done},
		{`{"hook_event_name":"Interrupt"}`, state.Idle},
	} {
		resp, err := handleHookWith(dir, "codex", strings.NewReader(tc.payload), "%42", func(string) bool { return false }, time.Now)
		if resp != "" || err != nil {
			t.Fatalf("hook %s returned %q, %v", tc.payload, resp, err)
		}
		if got, _ := state.Read(dir, "42"); got != tc.want {
			t.Errorf("hook %s set state %v, want %v", tc.payload, got, tc.want)
		}
	}
}

func TestPaneForThread(t *testing.T) {
	id := "01a20000-2222-7333-8444-555555555555"
	listing := "%1\tzsh\n%2\t01a20000-1111-7333-8444-55555... | other | demo\n%3\t01a20000-2222-7333-8444-55555... | Checking ... | demo\n%4\t01a2"
	if got := paneForThread(listing, id); got != "%3" {
		t.Errorf("paneForThread = %q, want %%3", got)
	}
	if got := paneForThread("%4\t01a2 | short\n%5\tRun test setup | demo", id); got != "" {
		t.Errorf("paneForThread matched %q, want none", got)
	}
}

func TestRole(t *testing.T) {
	dir := t.TempDir()
	if err := agent.WriteStages(filepath.Join(dir, "stages"), map[string]agent.Role{"%1": agent.Orchestrator, "%2": agent.Standing}); err != nil {
		t.Fatal(err)
	}
	if err := agent.WriteReport(agent.ReportsDir(dir), "3", agent.Report{Task: "T-1"}); err != nil {
		t.Fatal(err)
	}
	for pane, want := range map[string]string{"%1": "orchestrator", "%2": "standing", "%3": "worker", "%4": "none"} {
		if got, err := Role(dir, pane); err != nil || got != want {
			t.Errorf("Role(%s) = %q, %v; want %q", pane, got, err, want)
		}
	}
}

func TestTakeoverPrompt(t *testing.T) {
	saved := "/full-auto DOC-6 docs/plans/x.md\n\n" + workerProtocol("/am", "DOC-6", "")
	first := takeoverPrompt(saved, "claude claude-sonnet-5-5-medium", "")
	if !strings.Contains(first, "(claude claude-sonnet-5-5-medium)") || !strings.HasSuffix(first, takeoverMark+"/full-auto DOC-6 docs/plans/x.md") {
		t.Fatalf("first takeover:\n%s", first)
	}
	second := takeoverPrompt(first+"\n\n"+workerProtocol("/am", "DOC-6", ""), "codex", "bug")
	if strings.Count(second, "You are taking over") != 1 || !strings.HasSuffix(second, takeoverMark+"/full-auto DOC-6 docs/plans/x.md") {
		t.Fatalf("second takeover stacked or lost the task:\n%s", second)
	}
	if got := handedOff("claude", "codex"); got != "claude→codex" {
		t.Errorf("handedOff = %q", got)
	}
	if got := handedOff("agy", "agy"); got != "agy" {
		t.Errorf("handedOff same = %q", got)
	}
}

func TestAddWait(t *testing.T) {
	dir := t.TempDir()
	t0 := time.Unix(1_000_000, 0)
	_ = agent.WriteReport(agent.ReportsDir(dir), "5", agent.Report{Task: "T", Dispatched: t0.Unix()})
	addWait(dir, "5", t0.Add(-time.Hour), t0.Add(10*time.Minute)) // a wait from before dispatch counts from dispatch
	if r := agent.ReadReport(agent.ReportsDir(dir), "5"); r.Waited != 600 {
		t.Fatalf("waited = %d, want 600", r.Waited)
	}
	_ = agent.WriteReport(agent.ReportsDir(dir), "5", agent.Report{Task: "T", Dispatched: t0.Unix(), Status: agent.StatusDone, Waited: 600})
	addWait(dir, "5", t0, t0.Add(time.Hour)) // after done, Ready counts instead
	if r := agent.ReadReport(agent.ReportsDir(dir), "5"); r.Waited != 600 {
		t.Fatalf("waited after done = %d, want 600", r.Waited)
	}
}

func TestUsageLimit(t *testing.T) {
	footer := "\n╭──────╮\n│ >    │\n╰──────╯\n  ? for shortcuts\n\n\n"
	for _, msg := range []string{
		"You've hit your 5-hour limit · resets 2:50pm (Europe/Lisbon)",
		"You've hit your weekly limit · resets Dec 20 at 9am (Europe/Lisbon)",
		"You've hit your usage limit.",
		"You've hit your usage limit for gpt-6.3-astra.",
		"■ You've hit your usage limit. Upgrade to Plus to continue using Codex.",
		"■ You've hit your usage limit. Visit https://chatgpt.com/settings/usage to purchase more credits",
		"error: Third-party quota reached. Please switch to Gemini models to continue.",
		"RESOURCE_EXHAUSTED (code 429): quota exceeded",
		"You've hit your channel's monthly spend limit",
		"You've reached your Fable limit for this week",
		"You're out of extra usage",
		"You've reached your usage limit. Increase your limits to continue.",
		"Quota exceeded. Check your plan and billing details.",
		"You have exhausted your quota on this model.",
	} {
		if got := usageLimitLine("● working\n  ⎿  " + msg + footer); !strings.HasSuffix(got, msg) {
			t.Errorf("usageLimitLine(%q) = %q", msg, got)
		}
	}
	for name, tail := range map[string]string{
		"codex warning":  "⚠ Heads up, you have less than 5% of your 5h limit left" + footer,
		"claude warning": "You've used 90% of your weekly limit · resets 9am" + footer,
		"further up":     "You've hit your usage limit.\n" + strings.Repeat("output\n\n", 20),
		"worker's prose": `● Done. watch now matches "usage limit reached" and RESOURCE_EXHAUSTED.` + footer,
		"fast mode":      "You've hit your fast limit" + footer,
	} {
		if got := usageLimitLine(tail); got != "" {
			t.Errorf("%s: got %q, want none", name, got)
		}
	}
}

// A private tmux server: the orchestrator pane runs cat, so what is typed shows.
func TestNotifyOutOfUsage(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("no tmux")
	}
	sock, err := os.MkdirTemp("/tmp", "am") // short: socket paths are limited
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMUX", "")
	t.Setenv("TMUX_TMPDIR", sock)
	t.Cleanup(func() { _, _ = tmuxOut("kill-server"); os.RemoveAll(sock) })
	tm := func(args ...string) string {
		out, err := tmuxOut(args...)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	orch := tm("-f", "/dev/null", "new-session", "-d", "-P", "-F", "#{pane_id}", "-s", "s", "-x", "400", "stty -echo; exec cat")
	worker := tm("split-window", "-d", "-P", "-F", "#{pane_id}", "-t", orch, "exec sleep 60")
	time.Sleep(500 * time.Millisecond) // let stty run

	dir := t.TempDir()
	reports, key := agent.ReportsDir(dir), strings.TrimPrefix(worker, "%")
	if err := agent.WriteStages(filepath.Join(dir, "stages"), map[string]agent.Role{orch: agent.Orchestrator}); err != nil {
		t.Fatal(err)
	}
	if err := agent.WriteReport(reports, key, agent.Report{Session: "s", Window: "w", CLI: "claude", Blocked: 2}); err != nil {
		t.Fatal(err)
	}
	notify := func(st state.State, line string) *agent.Report {
		err := NotifyOutOfUsage(dir, []agent.Project{{Session: "s", Agents: []agent.Agent{{
			PaneID: worker, Session: "s", WindowName: "w", State: st,
			Report: agent.ReadReport(reports, key), OutOfUsage: line,
		}}}})
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(200 * time.Millisecond)
		return agent.ReadReport(reports, key)
	}
	typed := func() int { return strings.Count(tm("capture-pane", "-p", "-J", "-t", orch, "-S", "-"), "[report]") }
	const limit = "You've hit your usage limit."

	tm("copy-mode", "-t", orch)
	if r := notify(state.Idle, limit); r.Status != "" {
		t.Errorf("scrolled-up orchestrator: record = %+v, want untouched", r)
	}
	tm("send-keys", "-t", orch, "-X", "cancel")

	r := notify(state.Idle, limit)
	if r.Status != agent.StatusBlocked || r.Msg != "out of usage: "+limit || r.Blocked != 2 || typed() != 1 {
		t.Errorf("first call: typed %d, record = %+v", typed(), r)
	}
	before, _ := os.ReadFile(filepath.Join(reports, key))
	notify(state.Idle, limit)
	if after, _ := os.ReadFile(filepath.Join(reports, key)); string(after) != string(before) || typed() != 1 {
		t.Errorf("second call: typed %d, record:\n%s", typed(), after)
	}
	if r := notify(state.Thinking, ""); r.Status != "" || r.Blocked != 2 {
		t.Errorf("running again: record = %+v, want cleared", r)
	}
	if notify(state.Idle, limit); typed() != 2 {
		t.Errorf("second run-out: typed %d, want 2", typed())
	}
}

func TestWorkerCommandEffort(t *testing.T) {
	for _, c := range []struct {
		w    Worker
		want string // empty: must fail
	}{
		{Worker{CLI: "claude", Effort: "low"}, `claude --permission-mode auto -n 'fix-it' --effort low "$(cat '/p.md')"`},
		{Worker{CLI: "claude", Model: "opus", Effort: "xhigh"}, `claude --permission-mode auto -n 'fix-it' --model opus --effort xhigh "$(cat '/p.md')"`},
		{Worker{CLI: "agy", Model: "m", Effort: "max"}, `command agy --mode auto --model m --effort max -i "$(cat '/p.md')"`},
		{Worker{Effort: "medium"}, `command agy --mode auto --effort medium -i "$(cat '/p.md')"`},
		{Worker{CLI: "codex", Model: "gpt-5", Effort: "high"}, `codex --model gpt-5 -c 'model_reasoning_effort="high"' -- "$(cat '/p.md')"`},
		{Worker{CLI: "claude", Effort: "extreme"}, ""},
		{Worker{CLI: "codex", Effort: "none"}, ""},
		{Worker{CLI: "agy", Effort: "low; rm"}, ""},
		{Worker{CLI: "claude", Effort: "LOW"}, ""},
	} {
		got, err := workerCommand("fix-it", "/p.md", c.w)
		if (err != nil) != (c.want == "") || got != c.want {
			t.Errorf("workerCommand(%+v) = %q, %v; want %q", c.w, got, err, c.want)
		}
	}
	for _, c := range [][3]string{
		{"medium", "high", "medium→high"},
		{"", "", ""},
		{"", "high", "default→high"},
		{"medium", "", "medium→default"},
		{"medium→high", "high", "medium→high"},
		{"low", "low", "low"},
	} {
		if got := handedEffort(c[0], c[1]); got != c[2] {
			t.Errorf("handedEffort(%q, %q) = %q, want %q", c[0], c[1], got, c[2])
		}
	}
}

func TestPlannerProtocolAndTakeover(t *testing.T) {
	const cut = "---\nYou are the worker for task plan-foo"
	for _, typ := range []string{"plan", "", "bug"} {
		p := workerProtocol("/am", "plan-foo", typ)
		if !strings.HasPrefix(p, cut) || strings.Contains(p, "%") {
			t.Fatal(p)
		}
		got := takeoverPrompt("original\n\n"+p, "old", typ)
		if !strings.HasSuffix(got, takeoverMark+"original") {
			t.Fatal(got)
		}
		if typ == "plan" {
			for _, want := range []string{"explicit yes", "Never build", "Whenever you start background work", "before you write the brief", "## Planning progress"} {
				if !strings.Contains(p, want) {
					t.Errorf("missing %q", want)
				}
			}
			if strings.Contains(p, "Commit each step") || !strings.Contains(got, "## Planning progress") || strings.Contains(got, "git ") {
				t.Fatal(p, got)
			}
		} else {
			// Pin the original builder protocol and takeover byte for byte.
			if fmt.Sprintf("%x", sha256.Sum256([]byte(p+got))) != "e9f9374903466422198d12f3e7678b36c540499f07999f1922fc69570647cb1a" {
				t.Fatalf("builder text changed for %q", typ)
			}
		}
	}
}

func TestPlannerDispatch(t *testing.T) {
	f := newFake(t)
	data := t.TempDir()
	reports := agent.ReportsDir(data)
	if _, err := Dispatch(data, "%1", "foo", data, "task", Worker{Type: "plan"}); err == nil || !strings.Contains(err.Error(), "plan-") {
		t.Fatal(err)
	}
	if err := agent.WriteReport(reports, "1", agent.Report{Type: "plan"}); err != nil {
		t.Fatal(err)
	}
	dispatch := func() error { _, err := Dispatch(data, "%1", "foo", data, "task", Worker{CLI: "codex"}); return err }
	if err := dispatch(); err == nil || err.Error() != "planners don't launch workers; report done with the plan." {
		t.Fatal(err)
	}
	files, err := os.ReadDir(reports)
	role, _ := Role(data, "%1")
	if err != nil || len(files) != 1 || role != "worker" || len(f.calls("tmux")) != 0 || exists(filepath.Join(data, "prompts")) {
		t.Fatal("refusal changed state", role, files, err)
	}
	if err := agent.WriteStages(filepath.Join(data, "stages"), map[string]agent.Role{"%1": agent.Orchestrator}); err != nil {
		t.Fatal(err)
	}
	f.on("tmux", "display-message", "proj", "list-panes", "%1", "list-windows", "main", "new-window", "%2")
	if err := dispatch(); err != nil || agent.ReadReport(reports, "2") == nil {
		t.Fatal("orchestrator blocked", err)
	}
}

func TestPlannerHandoff(t *testing.T) {
	f := newFake(t)
	data := t.TempDir()
	prompts := filepath.Join(data, "prompts")
	if err := os.Mkdir(prompts, 0700); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(prompts, "proj-plan-foo-bar-1.md"), "wrong plan")
	for _, tc := range []struct{ name, typ, id string }{{"plan-foo", "plan", "2"}, {"foo", "bug", "3"}} {
		if err := agent.WriteReport(agent.ReportsDir(data), tc.id, agent.Report{Task: tc.name, CLI: "claude", Type: tc.typ}); err != nil {
			t.Fatal(err)
		}
		prefix := filepath.Join(prompts, "proj-"+tc.name+"-")
		write(t, prefix+"1.md", tc.name+" task\n\n"+workerProtocol("/am", tc.name, tc.typ))
		f.on("tmux", "display-message", "proj", "list-panes -t =proj:="+tc.name, "%"+tc.id+"\\t"+data)
		if _, err := Handoff(data, "%1", tc.name, Worker{CLI: "codex"}); err != nil {
			t.Fatal(err)
		}
		files, _ := filepath.Glob(prefix + "[0-9]*.md")
		if len(files) != 2 {
			t.Fatal(files)
		}
		b, err := os.ReadFile(files[1])
		exe, _ := workflowExecutable()
		if err != nil || !strings.HasSuffix(string(b), takeoverMark+tc.name+" task\n\n"+workerProtocol(exe, tc.name, tc.typ)) || strings.Contains(string(b), "## Planning progress") != (tc.typ == "plan") {
			t.Fatalf("%v %s", err, b)
		}
	}
}

func TestPlannerAllowsSiblingCleanup(t *testing.T) {
	r := newRig(t)
	data := t.TempDir()
	t.Setenv("HOME", data)
	f := newFake(t)
	f.on("rex", "--autostart=false", "!fail")
	f.on("tmux", "list-panes -a", "%2\\t100\\tproj\\t1\\tplan-foo\\tsh\\t"+r.main+"\\t0\\ttitle\\t1\\t1\\t\\n")
	if err := agent.WriteReport(agent.ReportsDir(data), "2", agent.Report{Dir: r.main, Type: "plan", Status: "done"}); err != nil {
		t.Fatal(err)
	}
	got := Cleanup(data, "%3", &agent.Report{Dir: r.wt})
	if exists(r.wt) || !exists(r.main) || r.branchExists(t) {
		t.Fatal(got)
	}
}

// agyFake is a fake tmux pane %2 whose shell (100) runs agy (200) in the
// foreground with a conversation open and screen on show.
func agyFake(t *testing.T, screen string) *fake {
	f := newFake(t)
	if err := os.WriteFile(filepath.Join(f.dir, "lsof"), []byte(fakeScript), 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(f.dir, "screen")
	write(t, file, screen)
	f.on("tmux", "display-message -p -t %2", "100", "display-message", "proj",
		"list-panes -t", "%2\\t/tmp", "list-panes", "%1", "list-windows", "main",
		"new-window", "%2", "capture-pane", "@"+file)
	f.on("ps", "-axo", "100 1 zsh\\n200 100 agy --mode auto -i task\\n", "-o pgid=,tpgid= -p 200", "200 200")
	f.on("lsof", "-Fn", "p200\\nn/x/conversations/abc.db\\n")
	wait, settle, watch := agyWait, agySettle, startWatch
	agyWait, agySettle, startWatch = 0, 0, func() {}
	t.Cleanup(func() { agyWait, agySettle, startWatch = wait, settle, watch })
	return f
}

const (
	agyRule    = "────────────────────\n"
	agyTyped   = "> task\n⣻ Generating...\n" + agyRule + "> /remote-control\n" + agyRule + "> /remote-control  Turn on remote control\n  ↑/↓ Navigate\n-- INSERT --\n\n\n"
	agyAsking  = "● Ran (rm x)\nRequesting permission for:\n   rm x\nRun this command?\n> 1. Yes, run command\n  4. No, cancel\n-- INSERT -- esc to cancel\n"
	agyAlready = agyRule + "> /remote-control\n  ⎿  Remote control on for this session.\n" + agyRule + "> \n" + agyRule + "-- INSERT --\n"
)

// typedKeys is each send-keys call to fake tmux, without the pane flags.
func typedKeys(f *fake) []string {
	var keys []string
	for _, c := range f.calls("tmux") {
		if c[0] == "send-keys" {
			keys = append(keys, strings.Join(c[3:], " "))
		}
	}
	return keys
}

func TestAgyRemoteControl(t *testing.T) {
	typed := []string{"-l /remote-control", "Enter"}
	for _, c := range []struct {
		name, screen string
		setup        func(*fake)
		want         []string
		on           bool
	}{
		{"conversation open", agyTyped, nil, typed, true},
		{"permission prompt: no Enter", agyAsking, nil, typed[:1], false},
		{"only in the transcript: no Enter", agyAlready, nil, typed[:1], false},
		{"no conversation before the timeout", agyTyped, func(f *fake) { f.on("lsof", "-Fn", "p200\\n") }, nil, false},
		{"shell in the foreground", agyTyped, func(f *fake) {
			f.on("ps", "-axo", "100 1 zsh\\n200 100 agy -i task\\n", "-o pgid=,tpgid= -p 200", "200 100")
		}, nil, false},
		{"agy exited", agyTyped, func(f *fake) { f.on("ps", "-axo", "100 1 zsh\\n") }, nil, false},
	} {
		f := agyFake(t, c.screen)
		if c.setup != nil {
			c.setup(f)
		}
		if on := agyRemoteControl("%2"); on != c.on {
			t.Errorf("%s: on = %v", c.name, on)
		}
		if got := typedKeys(f); !slices.Equal(got, c.want) {
			t.Errorf("%s: typed %q, want %q", c.name, got, c.want)
		}
	}
}

// agy quits partway: fake ps stops listing it once the condition holds.
func TestAgyQuitsMidway(t *testing.T) {
	for _, c := range []struct {
		name, gone string
		want       []string
	}{
		{"during the settle pause", `[ $(grep -c '^ps.-axo' "$FAKE_DIR/log") -gt 1 ]`, nil},
		{"after typing: no Enter", `grep -q send-keys "$FAKE_DIR/log"`, []string{"-l /remote-control"}},
	} {
		f := agyFake(t, agyTyped)
		ps := strings.Replace(fakeScript, `[ -f "$FAKE_DIR/$n.resp" ]`, `case "$*" in -axo*) if `+c.gone+`; then echo "100 1 zsh"; exit 0; fi;; esac
[ -f "$FAKE_DIR/$n.resp" ]`, 1)
		if err := os.WriteFile(filepath.Join(f.dir, "ps"), []byte(ps), 0o755); err != nil {
			t.Fatal(err)
		}
		if agyRemoteControl("%2") {
			t.Errorf("%s: reported on", c.name)
		}
		if got := typedKeys(f); !slices.Equal(got, c.want) {
			t.Errorf("%s: typed %q, want %q", c.name, got, c.want)
		}
	}
}

func TestLaunchWhenAgyNeverConverses(t *testing.T) {
	f := agyFake(t, agyTyped)
	f.on("lsof", "-Fn", "p200\\n")
	data := t.TempDir()
	t.Setenv("HOME", data)
	const off = "remote control is off: type /remote-control in its window"
	out, err := Dispatch(data, "%1", "foo", data, "task", Worker{})
	if err != nil || !strings.HasSuffix(out, off) {
		t.Fatalf("dispatch = %q, %v", out, err)
	}
	out, err = Handoff(data, "%1", "foo", Worker{})
	if err != nil || !strings.HasSuffix(out, off) {
		t.Fatalf("handoff = %q, %v", out, err)
	}
	if got := typedKeys(f); len(got) != 0 {
		t.Fatalf("typed %q", got)
	}
}

func TestLaunchRemoteControl(t *testing.T) {
	for _, cli := range []string{"agy", "claude", "codex"} {
		f := agyFake(t, agyTyped)
		data := t.TempDir()
		t.Setenv("HOME", data)
		for _, launch := range []func() (string, error){
			func() (string, error) { return Dispatch(data, "%1", "foo", data, "task", Worker{CLI: cli}) },
			func() (string, error) { return Handoff(data, "%1", "foo", Worker{CLI: cli}) },
		} {
			out, err := launch()
			if err != nil || strings.Contains(out, "remote control") {
				t.Fatalf("%s: %q, %v", cli, out, err)
			}
			want := 0
			if cli == "agy" {
				want = 2
			}
			if got := typedKeys(f); len(got) != want {
				t.Fatalf("%s: typed %q", cli, got)
			}
		}
	}
}
