package tmux

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Fenho/agent-monitor-go/internal/agent"
)

func put(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func check(t *testing.T, got, want string) {
	t.Helper()
	if got != want {
		t.Errorf("effort = %q, want %q", got, want)
	}
}

func TestClaudeEffortFromSessionCacheFile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	put(t, filepath.Join(home, ".claude/sessions/42.json"), `{"pid":42,"sessionId":"ab12-cd"}`)
	check(t, effortOf(agent.KindClaude, "42", "", "", "", ""), "") // status line not rendered yet
	put(t, filepath.Join(home, ".cache/agent-usage/claude-sessions/ab12-cd.json"),
		`{"session_id":"ab12-cd","effort":{"level":"xhigh"}}`)
	check(t, effortOf(agent.KindClaude, "42", "", "", "", ""), "xhigh")
	check(t, effortOf(agent.KindClaude, "43", "", "", "", ""), "") // no session file
}

func TestClaudeEffortOfTheBackgroundJobAPaneShows(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	put(t, filepath.Join(home, ".claude/sessions/1.json"), `{"sessionId":"aa","parkedJobId":"bb22"}`)
	put(t, filepath.Join(home, ".claude/sessions/2.json"), `{"sessionId":"bb22-cc","jobId":"bb22"}`)
	for id, level := range map[string]string{"aa": "low", "bb22-cc": "max"} {
		put(t, filepath.Join(home, ".cache/agent-usage/claude-sessions", id+".json"), `{"effort":{"level":"`+level+`"}}`)
	}
	check(t, effortOf(agent.KindClaude, "1", "", "claude", "", ""), "max")                  // parked
	check(t, effortOf(agent.KindClaude, "3", "", "/bin/claude attach bb22", "", ""), "max") // attached
	check(t, effortOf(agent.KindClaude, "3", "", "claude attach ffff", "", ""), "")
}

func TestCodexEffortFromLastTurnContextInRollout(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CODEX_HOME", home)
	put(t, filepath.Join(home, "config.toml"), "model_reasoning_effort = \"low\"\n")
	id := "01a27ef0-c54d-74b3-b1d2-02dd6c337552"
	title := id[:29] + "... | Run the plan | repo"
	check(t, codexEffort("", title), "low") // no rollout yet: config

	rollout := filepath.Join(home, "sessions/2026/12/16/rollout-2026-12-16T10-00-38-"+id+".jsonl")
	put(t, rollout, `{"type":"turn_context","payload":{"effort":"medium"}}
{"type":"response_item","payload":{"text":"\"turn_context\" effort max"}}
{"type":"turn_context","payload":{"effort":"high"}}
`)
	check(t, codexEffort("", title), "high")
	check(t, codexEffort(id, ""), "high")

	// Appended later, the last line still being written.
	f, err := os.OpenFile(rollout, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	f.WriteString(`{"type":"turn_context","payload":{"effort":`)
	check(t, codexEffort(id, ""), "high")
	f.WriteString(`"xhigh"}}` + "\n")
	check(t, codexEffort(id, ""), "xhigh")
}

func TestCodexEffortFromConfigIgnoresProfiles(t *testing.T) {
	check(t, parseCodexConfigEffort("model = \"x\"\nmodel_reasoning_effort = \"medium\"\n"), "medium")
	check(t, parseCodexConfigEffort("[profiles.deep]\nmodel_reasoning_effort = \"high\"\n"), "")
}

func TestAgyEffortFromLastSelectedModelElseFlag(t *testing.T) {
	log := filepath.Join(t.TempDir(), "cli.log")
	check(t, agyEffort(log, "agy --effort low"), "low") // no log yet
	line := func(label string) string {
		return `I1216 model_config_manager.go:379] Propagating selected model override to backend: label="` + label + "\"\n"
	}
	put(t, log, line("Gemini 4 Neon (Low)")+line("Gemini 4 Neon (High)"))
	check(t, agyEffort(log, "agy --effort low"), "high")
	put(t, log, line("Gemini 4 Neon (Low)")+line("Gemini 4 Neon (High)")+line("Some Model"))
	check(t, agyEffort(log, "agy --effort low"), "") // switched to a model without efforts
	check(t, agyEffort("", "agy"), "")
}

func TestAgyLogIsTheProcessStdout(t *testing.T) {
	got := parseLsofLogs("p7\nf1\nn/h/antigravity-cli/log/cli-own.log\nf16\nn/h/antigravity-cli/log/cli-other.log\n")
	if got["7"] != "/h/antigravity-cli/log/cli-own.log" {
		t.Errorf("log = %q", got["7"])
	}
}
