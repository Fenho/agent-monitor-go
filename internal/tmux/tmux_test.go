package tmux

import "testing"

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

func TestRunsClaudeWalksTree(t *testing.T) {
	tr := procTree{
		cmd: map[string]string{
			"100": "-zsh",
			"200": "node /Users/x/.claude/cli.js",
			"300": "sleep 5",
		},
		children: map[string][]string{
			"100": {"200"},
			"200": {"300"},
		},
	}
	if !tr.runsClaude("100") { // claude is a grandchild of the pane shell
		t.Error("runsClaude(100) = false, want true (descendant is claude)")
	}
	if tr.runsClaude("300") {
		t.Error("runsClaude(300) = true, want false")
	}
}
