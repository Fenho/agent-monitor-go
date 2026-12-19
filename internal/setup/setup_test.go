package setup

import (
	"bufio"
	"bytes"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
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
