package setup

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestInstall(t *testing.T) {
	home := t.TempDir()
	for _, k := range []string{"CODEX_HOME", "CLAUDE_CONFIG_DIR", "ANTIGRAVITY_CLI_DIR", "XDG_CONFIG_HOME", "TMUX", "TMUX_PANE"} {
		t.Setenv(k, "")
	}
	t.Setenv("HOME", home)
	t.Setenv("PATH", home+":/usr/bin:/bin")
	for _, name := range []string{"codex", "agy", "claude"} {
		if err := os.WriteFile(filepath.Join(home, name), nil, 0700); err != nil {
			t.Fatal(err)
		}
	}
	run := func(yes, dry bool) int {
		s := installer{yes: yes, dry: dry, seen: map[string]bool{}, out: io.Discard, input: bufio.NewScanner(strings.NewReader("n\n"))}
		s.install(home, home+"/checkout/agent-monitor")
		if len(s.errors) > 0 {
			t.Fatal(s.errors)
		}
		return s.changes
	}
	if run(true, true) != 0 || run(false, false) != 0 || run(true, false) == 0 || run(true, false) != 0 {
		t.Fatal("unexpected changes")
	}
	rules, err := os.ReadFile(filepath.Join(home, ".codex/rules/agent-monitor.rules"))
	if err != nil || !strings.Contains(string(rules), `"progress"`) {
		t.Fatal(string(rules), err)
	}
	for _, p := range []string{".codex/hooks.json", ".gemini/config/hooks.json", ".claude/settings.json", ".config/agent-monitor/models.md", ".codex/rules/agent-monitor.rules"} {
		if _, err := os.Stat(filepath.Join(home, p)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestMerge(t *testing.T) {
	s := installer{bin: "/bin/agent-monitor", out: io.Discard}
	for _, tc := range []struct {
		fn         edit
		old, match string
	}{
		{title, "[tui]\nterminal_title = [\n 'model-name'\n] # keep", "\"thread-id\",\"model-name\""},
		{instructions, "## Your role: orchestrator or not\nold\n## keep", "## keep"},
		{s.hooks("claude"), `{"statusLine":{"command":"keep"},"hooks":{"Stop":[{"hooks":[{"command":"keep"},{"command":"/old/agent-monitor hook"}]}]}}`, "keep"},
		{func(old string) (string, error) { return tmuxConfig(old, s.bin, true) }, `bind a display-popup -e NOTES_CMD=keep /old/agent-monitor
run-shell -b '/old/agent-monitor watch'
set-hook -g after-select-pane[900] 'display keep'
set-hook -g after-select-pane 'run-shell "/old/agent-monitor seen"'
run '~/.tmux/plugins/tpm/tpm'`, "after-select-pane[901]"},
	} {
		next, e := tc.fn(tc.old)
		if e != nil || !strings.Contains(next, tc.match) || !strings.Contains(next, "keep") || strings.Contains(next, "/old/") {
			t.Fatal(next, e)
		}
		if again, e := tc.fn(next); again != next || e != nil {
			t.Fatal(again, e)
		}
		if strings.Contains(next, "tpm/tpm") && (strings.Count(next, " watch") != 1 || strings.Count(next, " seen") != 3 || strings.Index(next, " save") > strings.Index(next, "tpm/tpm")) {
			t.Fatal(next)
		}
	}
}

func TestSafeEdit(t *testing.T) {
	p := t.TempDir() + "/settings"
	if err := os.WriteFile(p, []byte("["), 0600); err != nil {
		t.Fatal(err)
	}
	for _, fn := range []edit{title, (&installer{}).hooks("codex")} {
		if _, e := fn("["); e == nil {
			t.Fatal("accepted malformed file")
		}
	}
	for _, v := range []string{"first", "second"} {
		s := installer{yes: true, out: io.Discard, seen: map[string]bool{}}
		s.file(p, func(string) (string, error) { return v, nil })
		if b, e := os.ReadFile(p + ".bak"); e != nil || string(b) != "[" {
			t.Fatal(e, s.errors)
		}
	}
}

func TestUsage(t *testing.T) {
	if _, e := exec.LookPath("jq"); e != nil {
		t.Skip("needs jq")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", home)
	cmd := exec.Command("sh", "-c", statusLine)
	cmd.Stdin = strings.NewReader(`{"session_id":"sample","rate_limits":{"five_hour":{"used_percentage":23,"resets_at":4102444800}}}`)
	if data, e := cmd.CombinedOutput(); e != nil {
		t.Fatal(string(data), e)
	}
	python, e := exec.LookPath("python3")
	if e != nil {
		t.Skip("needs python3")
	}
	cmd = exec.Command(python, "../../skills/dispatch/usage")
	cmd.Env = []string{"HOME=" + home, "PATH=" + home}
	if data, e := cmd.CombinedOutput(); e != nil || !bytes.Contains(data, []byte("77% left")) {
		t.Fatal(string(data), e)
	}
}

// The plain table orchestrators read and --json, from the same fixtures.
func TestUsageJSON(t *testing.T) {
	python, e := exec.LookPath("python3")
	if e != nil {
		t.Skip("needs python3")
	}
	home := t.TempDir()
	put := func(path, body string, mode os.FileMode) {
		path = filepath.Join(home, path)
		if e := os.MkdirAll(filepath.Dir(path), 0700); e != nil {
			t.Fatal(e)
		}
		if e := os.WriteFile(path, []byte(body), mode); e != nil {
			t.Fatal(e)
		}
	}
	run := func(args ...string) string {
		cmd := exec.Command(python, append([]string{"../../skills/dispatch/usage"}, args...)...)
		cmd.Env = []string{"HOME=" + home, "CODEX_HOME=" + home, "PATH=" + home, "TZ=UTC"}
		data, e := cmd.Output()
		if e != nil {
			t.Fatal(string(data), e)
		}
		return string(data)
	}
	rows := func() (got []string) {
		var rs []struct {
			Provider, Window, Note string
			Left                   *float64
			Reset                  *float64
			At                     *float64
		}
		if e := json.Unmarshal([]byte(run("--json")), &rs); e != nil {
			t.Fatal(e)
		}
		for _, r := range rs {
			s := r.Provider + " " + r.Window
			if r.Left != nil {
				s += fmt.Sprintf(" %.0f", *r.Left)
			}
			if r.Reset != nil {
				s += fmt.Sprintf(" @%d", int64(*r.Reset))
			}
			if r.At != nil {
				s += " dated"
			}
			if r.Note != "" {
				s += " (" + r.Note + ")"
			}
			got = append(got, s)
		}
		return got
	}
	check := func(plain []string, want ...string) {
		t.Helper()
		out := run()
		for _, line := range plain {
			if !strings.Contains(strings.Join(strings.Fields(out), " "), line) {
				t.Errorf("plain lacks %q:\n%s", line, out)
			}
		}
		if got := rows(); !slices.Equal(got, want) {
			t.Errorf("json %q, want %q", got, want)
		}
	}

	// nothing to read: no session, no agy
	check([]string{"claude ? ? no data: open a Claude Code session", "codex ? ? no data: no recent Codex session", "agy ? ? agy usage failed"},
		"claude ? (no data: open a Claude Code session)", "codex ? (no data: no recent Codex session)", "agy ? (agy usage failed)")

	put(".cache/agent-usage/claude-statusline.json", `{"rate_limits":{"five_hour":{"used_percentage":81,"resets_at":4102444800},"seven_day":{"used_percentage":90,"resets_at":1}}}`, 0600)
	put("sessions/2000/01/01/rollout-a.jsonl", `{"rate_limits":{"primary":{"window_minutes":300,"used_percent":66,"resets_at":4102444800}}}`+"\n", 0600)
	put("agy", "#!/bin/sh\nprintf 'Gemini Models\\tWeekly Limit Remaining\\t70%%\\t2100-01-01T00:00:00Z\\nClaude and GPT models\\tFive Hour Limit Remaining\\tdisabled\\t\\n'\n", 0700)
	check([]string{"claude 5h 19% left resets Fri 01 Jan 00:00", "claude week 100% left reset already", "codex 5h 34% left",
		"agy gemini week 70% left resets 2100-01-01 00:00 UTC live", "agy claude+gpt 5h disabled live"},
		"claude 5h 19 @4102444800 dated", "claude week 100 @1 dated", "codex 5h 34 @4102444800 dated",
		"agy gemini week 70 @4102444800 dated", "agy claude+gpt 5h dated (disabled)")

	// decimals, NaN, a date out of range and an agy that is not text are still JSON
	put(".cache/agent-usage/claude-statusline.json", `{"rate_limits":{"five_hour":{"used_percentage":NaN,"resets_at":4102444800.5},"seven_day":{"used_percentage":1,"resets_at":1e20}}}`, 0600)
	put("agy", "#!/bin/sh\nprintf '\\377\\n'\n", 0700)
	if got := rows(); len(got) != 3 || got[0] != "claude 5h @4102444800 dated" || got[2] != "agy ? (agy usage failed)" {
		t.Error(got)
	}

	// an agy that fails without a word is said, in both forms
	put("agy", "#!/bin/sh\nexit 1\n", 0700)
	if got := rows(); got[len(got)-1] != "agy ? (agy usage failed)" || !strings.Contains(run(), "agy usage failed") {
		t.Error(got, run())
	}

	// an idle session's redraw is newer than the active session's file, but its limits are old
	session := func(name, limits string, age time.Duration) {
		path := ".cache/agent-usage/claude-sessions/" + name + ".json"
		put(path, `{"rate_limits":{`+limits+`}}`, 0600)
		at := time.Now().Add(-age)
		if e := os.Chtimes(filepath.Join(home, path), at, at); e != nil {
			t.Fatal(e)
		}
	}
	session("active", `"five_hour":{"used_percentage":40,"resets_at":4102444800},"seven_day":{"used_percentage":99,"resets_at":4102444800}`, time.Hour)
	session("older-window", `"five_hour":{"used_percentage":10,"resets_at":4102440000},"seven_day":{"used_percentage":20,"resets_at":4102444800}`, time.Minute)
	session("idle", `"seven_day":{"used_percentage":37,"resets_at":4102444800}`, 0)
	if got := rows(); got[0] != "claude 5h 60 @4102444800 dated" || got[1] != "claude week 1 @4102444800 dated" {
		t.Error(got)
	}
	// with no window still running, the newest file as before
	for _, name := range []string{"active", "older-window"} {
		session(name, `"five_hour":{"used_percentage":40,"resets_at":1}`, time.Hour)
	}
	if got := rows(); got[0] != "claude week 63 @4102444800 dated" {
		t.Error(got)
	}

	// a Codex file it cannot make sense of leaves the other providers
	put("sessions/2000/01/01/rollout-a.jsonl", `{"rate_limits":{"primary":{"used_percent":66}}}`+"\n", 0600)
	if got := rows(); len(got) < 3 || got[1] != "codex ? (no data: unreadable Codex session)" {
		t.Error(got)
	}
}

// The dashboard's way in runs the checkout's script with --json.
func TestUsageJSONCommand(t *testing.T) {
	exe, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	skills := filepath.Join(filepath.Dir(exe), "skills") // next to the test binary
	t.Cleanup(func() { os.RemoveAll(skills) })
	for _, f := range []string{"dispatch/usage", "council/ask", "dispatch/SKILL.md", "council/SKILL.md"} {
		path := filepath.Join(skills, f)
		if e := os.MkdirAll(filepath.Dir(path), 0700); e != nil {
			t.Fatal(e)
		}
		if e := os.WriteFile(path, []byte("#!/bin/sh\necho \"$@\"\n"), 0700); e != nil {
			t.Fatal(e)
		}
	}
	if data, e := UsageJSON(t.Context()); e != nil || string(data) != "--json\n" {
		t.Fatal(string(data), e)
	}
}

func TestProjectCheckout(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	git := func(args ...string) {
		c := exec.Command("git", args...)
		c.Dir = dir
		if data, e := c.CombinedOutput(); e != nil {
			t.Fatal(string(data), e)
		}
	}
	git("init", "a/app")
	git("-C", "a/app", "-c", "user.name=Example", "-c", "user.email=example@example.invalid", "commit", "--allow-empty", "-m", "initial")
	git("-C", "a/app", "worktree", "add", "--detach", filepath.Join(dir, "linked"))
	git("init", "b/app")
	notes := func(path string) string {
		t.Chdir(filepath.Join(dir, path))
		_, file, e := Project()
		if e != nil {
			t.Fatal(e)
		}
		return file
	}
	if notes("a/app") != notes("linked") || notes("a/app") == notes("b/app") {
		t.Fatal("checkout mapping")
	}
}

func TestExistingRules(t *testing.T) {
	dir := t.TempDir()
	cmds := [][]string{{"agent-monitor", "role"}, {"agent-monitor", "usage"}}
	existing := "prefix_rule(pattern=[\"agent-monitor\",[\"role\",\"watch\"]], decision=\"allow\")\n"
	if e := os.WriteFile(dir+"/default.rules", []byte(existing), 0600); e != nil {
		t.Fatal(e)
	}
	next, e := codexRules(dir, cmds)("")
	if e != nil || strings.Contains(next, "role") || !strings.Contains(next, "usage") {
		t.Fatal(next, e)
	}
	bad := existing + "broken("
	if e := os.WriteFile(dir+"/agent-monitor.rules", []byte(bad), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e := codexRules(dir, cmds)(bad); e == nil {
		t.Fatal("accepted malformed rules")
	}
}

func TestPreview(t *testing.T) {
	p := t.TempDir() + "/settings.json"
	if e := os.WriteFile(p, []byte(`{"env":{"TOKEN":"unrelated"}}`), 0600); e != nil {
		t.Fatal(e)
	}
	var out bytes.Buffer
	s := installer{dry: true, seen: map[string]bool{}, out: &out, bin: "agent-monitor"}
	s.file(p, s.hooks("claude"))
	if strings.Contains(out.String(), "unrelated") || !strings.Contains(out.String(), "agent-monitor hook") {
		t.Fatal(out.String())
	}
}
