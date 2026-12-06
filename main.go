// Command agent-monitor is a Kanban-style TUI for monitoring AI coding agents
// (Claude Code, Antigravity, Gemini CLI) across tmux sessions. See SPEC.md for
// the behavioral specification.
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Fenho/agent-monitor-go/internal/tmux"
	"github.com/Fenho/agent-monitor-go/internal/ui"
)

func main() {
	cfg := ui.Config{
		StateDir:        envStr("STATE_DIR", "/tmp/claude-agent-states"),
		RefreshInterval: time.Duration(envInt("REFRESH_INTERVAL", 5)) * time.Second,
		DataDir:         envStr("DATA_DIR", ""),
		NotesCmd:        os.Getenv("NOTES_CMD"),
		Shell:           envStr("SHELL", "/bin/sh"),
		MinColW:         envInt("MIN_COL_W", 22),
	}

	// `agent-monitor scan` prints discovered agents as JSON and exits — a
	// headless view of the same discovery the TUI uses (handy for debugging
	// and scripting, and runs without a TTY).
	if len(os.Args) > 1 && os.Args[1] == "scan" {
		quests, _, err := tmux.Scan(cfg.StateDir)
		if err != nil {
			fmt.Fprintln(os.Stderr, "agent-monitor:", err)
			os.Exit(1)
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(quests)
		return
	}

	// `save` / `restore` run as tmux-resurrect hooks so agent conversations
	// come back after a crash; see internal/tmux/resume.go.
	if len(os.Args) > 1 && (os.Args[1] == "save" || os.Args[1] == "restore") {
		data := func(name string) string { return filepath.Join(cfg.DataDir, name) }
		var n int
		var err error
		if os.Args[1] == "save" {
			n, err = tmux.Save(data("resume"), data("stage-events"))
		} else {
			n, err = tmux.Restore(data("resume"), data("stages"), data("stage-events"))
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "agent-monitor:", err)
			os.Exit(1)
		}
		fmt.Printf("agent-monitor %s: %d agents\n", os.Args[1], n)
		return
	}

	// `hook` handles Claude Code and Antigravity lifecycle hooks on stdin,
	// writing per-pane/conversation state into STATE_DIR. Always prints `{}`
	// and exits 0 so hook failures never block an agent turn.
	if len(os.Args) > 1 && os.Args[1] == "hook" {
		argState := ""
		if len(os.Args) > 2 {
			argState = os.Args[2]
		}
		var stdin io.Reader
		if fi, err := os.Stdin.Stat(); err == nil && (fi.Mode()&os.ModeCharDevice) == 0 {
			stdin = os.Stdin
		}
		resp, _ := tmux.HandleHook(cfg.StateDir, argState, stdin, os.Getenv("TMUX_PANE"))
		fmt.Println(resp)
		return
	}

	// `seen [pane_id]` clears DONE for all panes in the given pane's window
	// (wired to tmux pane/window/session switch hooks).
	if len(os.Args) > 1 && os.Args[1] == "seen" {
		paneID := ""
		if len(os.Args) > 2 {
			paneID = os.Args[2]
		}
		_ = tmux.MarkWindowSeen(cfg.StateDir, paneID)
		return
	}

	p := tea.NewProgram(ui.New(cfg), tea.WithAltScreen())
	if _, err := p.Run(); err != nil {
		fmt.Fprintln(os.Stderr, "agent-monitor:", err)
		os.Exit(1)
	}
}

func envStr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	if key == "DATA_DIR" {
		return filepath.Join(os.Getenv("HOME"), ".local", "share", "agent-monitor")
	}
	return def
}

func envInt(key string, def int) int {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return def
}
