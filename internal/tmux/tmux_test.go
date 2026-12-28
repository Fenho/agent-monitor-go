package tmux

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Fenho/agent-monitor-go/internal/agent"
	"github.com/Fenho/agent-monitor-go/internal/state"
	"github.com/Fenho/agent-monitor-go/skills"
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
	resp, err := handleHookWith(dir, "", "", strings.NewReader(`{"hook_event_name":"Stop","session_id":"s1"}`), "%48", hidden, now)
	if err != nil || resp != "{}" {
		t.Fatalf("claude Stop = (%q, %v)", resp, err)
	}
	if st, _ := state.Read(dir, "48"); st != state.Done {
		t.Fatalf("claude Stop hidden = %v, want Done", st)
	}

	// Claude Notification idle_prompt should NOT overwrite Done with Waiting
	_, _ = handleHookWith(dir, "", "", strings.NewReader(`{"hook_event_name":"Notification","notification_type":"idle_prompt"}`), "%48", hidden, now)
	if st, _ := state.Read(dir, "48"); st != state.Done {
		t.Fatalf("idle_prompt overwrote Done: %v", st)
	}

	// Claude Notification permission_prompt -> Waiting
	_, _ = handleHookWith(dir, "", "", strings.NewReader(`{"hook_event_name":"Notification","notification_type":"permission_prompt"}`), "%48", hidden, now)
	if st, _ := state.Read(dir, "48"); st != state.Waiting {
		t.Fatalf("permission_prompt = %v, want Waiting", st)
	}

	// Claude PreToolUse AskUserQuestion -> Waiting; PostToolUse -> Thinking
	_, _ = handleHookWith(dir, "", "", strings.NewReader(`{"hook_event_name":"PreToolUse","tool_name":"AskUserQuestion"}`), "%48", hidden, now)
	if st, _ := state.Read(dir, "48"); st != state.Waiting {
		t.Fatalf("claude AskUserQuestion = %v, want Waiting", st)
	}
	_, _ = handleHookWith(dir, "", "", strings.NewReader(`{"hook_event_name":"PostToolUse","tool_name":"AskUserQuestion"}`), "%48", hidden, now)
	if st, _ := state.Read(dir, "48"); st != state.Thinking {
		t.Fatalf("claude PostToolUse = %v, want Thinking", st)
	}

	// Claude Stop while pane is visible -> Idle (already seen)
	_, _ = handleHookWith(dir, "", "", strings.NewReader(`{"hook_event_name":"Stop"}`), "%48", visible, now)
	if st, _ := state.Read(dir, "48"); st != state.Idle {
		t.Fatalf("claude Stop visible = %v, want Idle", st)
	}

	// Antigravity PreInvocation -> Thinking (written under both pane and conversationId)
	_, _ = handleHookWith(dir, "", "", strings.NewReader(`{"hookEventName":"PreInvocation","conversationId":"agy-uuid"}`), "%68", hidden, now)
	if st, _ := state.Read(dir, "68"); st != state.Thinking {
		t.Fatalf("agy PreInvocation pane = %v, want Thinking", st)
	}
	if st, _ := state.Read(dir, "agy-uuid"); st != state.Thinking {
		t.Fatalf("agy PreInvocation conv = %v, want Thinking", st)
	}

	// Antigravity PreToolUse ask_question -> Waiting and returns {"decision":"allow"}
	resp, err = handleHookWith(dir, "", "", strings.NewReader(`{"hookEventName":"PreToolUse","conversationId":"agy-uuid","toolCall":{"name":"ask_question"}}`), "%68", hidden, now)
	if err != nil || resp != `{"decision":"allow"}` {
		t.Fatalf("agy PreToolUse = (%q, %v), want allow", resp, err)
	}
	if st, _ := state.Read(dir, "agy-uuid"); st != state.Waiting {
		t.Fatalf("agy ask_question = %v, want Waiting", st)
	}

	// Antigravity Stop without TMUX_PANE -> Done under conversationId
	_, _ = handleHookWith(dir, "", "", strings.NewReader(`{"hookEventName":"Stop","conversationId":"agy-uuid","terminationReason":"NO_TOOL_CALL"}`), "", hidden, now)
	if st, _ := state.Read(dir, "agy-uuid"); st != state.Done {
		t.Fatalf("agy Stop = %v, want Done", st)
	}

	// Antigravity Stop on USER_CANCELED -> Idle
	_, _ = handleHookWith(dir, "", "", strings.NewReader(`{"hookEventName":"Stop","conversationId":"agy-uuid","terminationReason":"USER_CANCELED"}`), "", hidden, now)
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
		resp, err := handleHookWith(dir, "", "codex", strings.NewReader(tc.payload), "%42", func(string) bool { return false }, time.Now)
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
	if !strings.Contains(first, "`## Decided without you`") {
		t.Errorf("takeover doesn't name the departures to keep:\n%s", first)
	}
	// A prompt saved before the shared rule was added is still cut.
	old := "the task\n\n---\nYou are the worker for task DOC-6, launched by this project's orchestrator into tmux window DOC-6. Work here until the task is done; don't wait for the orchestrator.\n- Ask the user directly in this window for decisions that are theirs. Nobody else answers for them.\n"
	if got := takeoverPrompt(old, "codex", ""); !strings.HasSuffix(got, takeoverMark+"the task") {
		t.Errorf("old protocol not cut:\n%s", got)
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
	newFake(t)
	started := 0
	startDeliver = func(string) { started++ }
	dir := t.TempDir()
	reports := agent.ReportsDir(dir)
	if err := agent.WriteReport(reports, "2", agent.Report{Session: "s", Window: "w", CLI: "agy→claude", Model: "x→opus", Blocked: 2}); err != nil {
		t.Fatal(err)
	}
	notify := func(st state.State, line string) *agent.Report {
		t.Helper()
		err := NotifyOutOfUsage(dir, []agent.Project{{Session: "s", Agents: []agent.Agent{{
			PaneID: "%2", Session: "s", WindowName: "w", State: st,
			Report: agent.ReadReport(reports, "2"), OutOfUsage: line,
		}}}})
		if err != nil {
			t.Fatal(err)
		}
		return agent.ReadReport(reports, "2")
	}
	const limit = "You've hit your usage limit."

	r := notify(state.Idle, limit)
	if r.Status != agent.StatusBlocked || r.Msg != "out of usage: "+limit || r.Blocked != 2 || r.Pending != agent.PendingWaiting || started != 1 {
		t.Errorf("first call: started %d, record = %+v", started, r)
	}
	if got, want := reportLine("/am", *r), `[report] w blocked: its CLI (claude opus) is out of usage: "You've hit your usage limit.". Check its pane, then hand it off: /am handoff w --cli <cli> --model <model>`; got != want {
		t.Errorf("line = %q", got)
	}
	if again := notify(state.Idle, limit); *again != *r || started != 2 { // still waiting: a dead sender is replaced
		t.Errorf("second call: started %d, record = %+v", started, again)
	}
	r.Pending = "" // delivered
	_ = agent.WriteReport(reports, "2", *r)
	if again := notify(state.Idle, limit); again.Pending != "" || started != 2 {
		t.Errorf("told already: started %d, record = %+v", started, again)
	}
	if r := notify(state.Thinking, ""); r.Status != "" || r.Blocked != 2 || r.Pending != "" {
		t.Errorf("running again: record = %+v, want cleared", r)
	}
	if r := notify(state.Idle, limit); r.Pending != agent.PendingWaiting {
		t.Errorf("second run-out: record = %+v", r)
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

// The rule on who decides lives in skills/dispatch/decisions.md only: both
// prompts carry that file once, and no old definition is left in the skills.
func TestWhoDecidesHasOneHome(t *testing.T) {
	read := func(path string) string {
		b, err := os.ReadFile(filepath.Join("../..", path))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	flat := func(s string) string { return strings.Join(strings.Fields(s), " ") }
	rule := read("skills/dispatch/decisions.md")
	if !strings.Contains(rule, "## Decided without you") {
		t.Fatal("the rule doesn't say where to record a departure")
	}
	texts := map[string]string{}
	for _, typ := range []string{"", "plan"} {
		p := workerProtocol("/am", "plan-foo", typ)
		if strings.Count(p, rule) != 1 || strings.Count(p, "# Who decides") != 1 {
			t.Errorf("type %q: want the rule exactly once:\n%s", typ, p)
		}
		texts["prompt "+typ] = flat(p)
	}
	for _, f := range []string{"skills/dispatch/SKILL.md", "skills/dispatch/review.md", "skills/council/SKILL.md"} {
		texts[f] = flat(read(f))
		if !strings.Contains(texts[f], "decisions.md") {
			t.Errorf("%s doesn't point to decisions.md", f)
		}
	}
	for name, text := range texts {
		for _, old := range []string{"hard to undo. Look up", "is hard to undo", "changes what they see", "changes what the user sees",
			"scope, decisions or proof", "needs a new yes", "let them object", "for decisions that are theirs",
			"Take decisions and remaining blockers", "require the user's yes on the change",
			"get the user's yes on it", "Only answer decisions already recorded",
			"name and angle and ask once", "After agreement save it"} {
			if strings.Contains(text, old) {
				t.Errorf("%s still has %q", name, old)
			}
		}
	}
	if !strings.Contains(texts["skills/dispatch/review.md"], "Drop any `[blocker]` that repeats a `[decision]`: only what the user rejects becomes a blocker.") {
		t.Error("review.md: a repeated blocker could reverse the user's yes")
	}
	// This question is written in two skills, so a changed copy must fail.
	const oneHome = "Does the change make one fact, rule or setting live in several places? Keep one definition, or have a test that fails when a copy is missed. Leave harmless repetition alone."
	for _, f := range []string{"skills/dispatch/review.md", "skills/council/SKILL.md"} {
		if strings.Count(texts[f], oneHome) != 1 {
			t.Errorf("%s: want the one-home question once", f)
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
			for _, want := range []string{"explicit yes", "Never build", "Whenever you start background work", "before you write the brief", "## Planning progress",
				"Explain before you ask", "what happens today", "Ask only whether that is what they mean", "## What we're building",
				"one question at a time, the one that changes the most", "what the user would notice with each option", "your recommendation",
				"Ask only about choices that are the user's under \"Who decides\"", "Defaults I picked", "go back to the example, explain again",
				"goes through \"Who decides\" too", "without a separate stop", "explain only the change",
				"Ask nothing else before that", "no file or function names", "concrete example", "wait for the answer",
				"ask anew with your recommendation", "take silence as a yes", "never pass one on as written",
				"If the plan already has that section", "confirm it the same way"} {
				if !strings.Contains(p, want) {
					t.Errorf("missing %q", want)
				}
			}
			if strings.Contains(p, "Commit each step") || !strings.Contains(got, "## Planning progress") || strings.Contains(got, "git ") {
				t.Fatal(p, got)
			}
		} else {
			// Pin the builder orders and takeover byte for byte. The shared rule
			// is left out: TestWhoDecidesHasOneHome compares it with its file.
			if fmt.Sprintf("%x", sha256.Sum256([]byte(strings.TrimSuffix(p, skills.Decisions)+got))) != "a99f57d490adc0b96af8736a3211eee4dd445c5c2206f8b0d06fb025647fb113" {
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

// An agy launch says remote control is off and nothing is typed into its pane;
// other CLIs are launched as before.
func TestLaunchSaysAgyRemoteControlOff(t *testing.T) {
	watch := startWatch
	startWatch = func() {}
	t.Cleanup(func() { startWatch = watch })
	const off = "; remote control is off: type /remote-control in its window"
	for _, cli := range []string{"agy", "claude", "codex"} {
		f := newFake(t)
		data := t.TempDir()
		t.Setenv("HOME", data)
		f.on("tmux", "display-message", "proj", "list-panes -t", "%2\\t/tmp", "list-panes", "%1", "list-windows", "main", "new-window", "%2")
		for _, launch := range []func() (string, error){
			func() (string, error) { return Dispatch(data, "%1", "foo", data, "task", Worker{CLI: cli}) },
			func() (string, error) { return Handoff(data, "%1", "foo", Worker{CLI: cli}) },
		} {
			out, err := launch()
			if err != nil || strings.HasSuffix(out, off) != (cli == "agy") {
				t.Fatalf("%s: %q, %v", cli, out, err)
			}
			if slices.ContainsFunc(f.calls("tmux"), func(c []string) bool { return c[0] == "send-keys" }) {
				t.Fatalf("%s: typed into the pane", cli)
			}
		}
	}
}

func TestDispatchPlannerAndShip(t *testing.T) {
	f := newFake(t)
	data := t.TempDir()
	t.Setenv("HOME", data)
	card := filepath.Join(data, "scorecard.md")
	f.on("tmux", "display-message", "proj", "list-panes", "%1", "list-windows", "main", "new-window", "%2", "kill-pane", "")
	f.on("ps", "-o lstart=", fakeStart)

	if _, err := Dispatch(data, "%1", "feat", data, "build feat", Worker{
		CLI: "codex", Model: "gpt-5", Effort: "high", Type: "backend", Planner: "claude-opus-4-6",
	}); err != nil {
		t.Fatal(err)
	}
	rec := agent.ReadReport(agent.ReportsDir(data), "2")
	if rec == nil || rec.Planner != "claude-opus-4-6" {
		t.Fatalf("record = %+v, want Planner=claude-opus-4-6", rec)
	}
	a := agent.Agent{PaneID: "%2", AgentPID: "99", Kind: agent.KindCodex, Session: "proj", Branch: "feat", Report: rec}
	if _, err := Ship(data, card, a, agent.Accepted); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(card)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	row := lines[len(lines)-1]
	t.Logf("shipped row: %s", row)
	if !strings.HasSuffix(row, "| claude-opus-4-6 |") {
		t.Fatalf("row = %q, want Planner=claude-opus-4-6", row)
	}

	// Without --planner, record and scorecard cell stay empty (not guessed).
	f.on("tmux", "display-message", "proj", "list-panes", "%1", "list-windows", "main", "new-window", "%3", "kill-pane", "")
	if _, err := Dispatch(data, "%1", "trivial", data, "small fix", Worker{CLI: "claude", Model: "sonnet", Type: "bug"}); err != nil {
		t.Fatal(err)
	}
	rec2 := agent.ReadReport(agent.ReportsDir(data), "3")
	if rec2 == nil || rec2.Planner != "" {
		t.Fatalf("record without planner = %+v, want empty Planner", rec2)
	}
	a2 := agent.Agent{PaneID: "%3", AgentPID: "99", Kind: agent.KindClaude, Session: "proj", Branch: "trivial", Report: rec2}
	if _, err := Ship(data, card, a2, agent.Accepted); err != nil {
		t.Fatal(err)
	}
	raw, _ = os.ReadFile(card)
	lines = strings.Split(strings.TrimSpace(string(raw)), "\n")
	if row2 := lines[len(lines)-1]; !strings.HasSuffix(row2, "|  |") {
		t.Fatalf("row without planner = %q, want empty cell", row2)
	}

	// Planner's own dispatch (type plan) leaves Planner empty even if passed.
	f.on("tmux", "display-message", "proj", "list-panes", "%1", "list-windows", "main", "new-window", "%4")
	if _, err := Dispatch(data, "%1", "plan-next", data, "plan it", Worker{CLI: "claude", Model: "claude-opus-4-6", Type: "plan", Planner: "claude-opus-4-6"}); err != nil {
		t.Fatal(err)
	}
	if rec3 := agent.ReadReport(agent.ReportsDir(data), "4"); rec3 == nil || rec3.Planner != "" {
		t.Fatalf("plan record = %+v, want empty Planner", rec3)
	}
}

func TestHandoffKeepsPlanner(t *testing.T) {
	f := newFake(t)
	data := t.TempDir()
	t.Setenv("HOME", data)
	card := filepath.Join(data, "scorecard.md")
	f.on("tmux", "display-message", "proj", "list-panes -t =proj:=feat", "%2\\t"+data, "list-panes", "%1", "list-windows", "main", "new-window", "%2", "respawn-pane", "", "kill-pane", "")
	f.on("ps", "-o lstart=", fakeStart)

	if _, err := Dispatch(data, "%1", "feat", data, "build feat", Worker{
		CLI: "claude", Model: "sonnet", Type: "backend", Planner: "claude-opus-4-6",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := Handoff(data, "%1", "feat", Worker{CLI: "codex", Model: "gpt-5"}); err != nil {
		t.Fatal(err)
	}
	rec := agent.ReadReport(agent.ReportsDir(data), "2")
	if rec == nil || rec.CLI != "claude→codex" || rec.Model != "sonnet→gpt-5" || rec.Planner != "claude-opus-4-6" {
		t.Fatalf("record after handoff = %+v", rec)
	}
	a := agent.Agent{PaneID: "%2", AgentPID: "99", Kind: agent.KindCodex, Session: "proj", Branch: "feat", Report: rec}
	if _, err := Ship(data, card, a, agent.Accepted); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(card)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if row := lines[len(lines)-1]; !strings.Contains(row, "| claude→codex | sonnet→gpt-5 |") || !strings.HasSuffix(row, "| claude-opus-4-6 |") {
		t.Fatalf("row after handoff = %q", row)
	}
}
