// Command agent-monitor is a Kanban-style TUI for monitoring AI coding agents
// (Claude Code, Antigravity, Gemini CLI, Codex) across tmux sessions. See SPEC.md for
// the behavioral specification.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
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
		quests, _, err := tmux.Scan(cfg.StateDir, cfg.DataDir)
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
			n, err = tmux.Restore(data("resume"), data("stages"), data("stage-events"), data("reports"))
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "agent-monitor:", err)
			os.Exit(1)
		}
		fmt.Printf("agent-monitor %s: %d agents\n", os.Args[1], n)
		return
	}

	// `dispatch` (orchestrator), `report` (worker) and `role` (either) are the
	// CLI half of the orchestrator workflow; see internal/tmux/dispatch.go.
	if len(os.Args) > 1 && (os.Args[1] == "dispatch" || os.Args[1] == "report" || os.Args[1] == "role" || os.Args[1] == "handoff") {
		out, err := runWorkflow(cfg.DataDir, os.Args[1], os.Args[2:])
		if err != nil {
			fmt.Fprintln(os.Stderr, "agent-monitor:", err)
			os.Exit(1)
		}
		fmt.Println(out)
		return
	}

	// `watch` tells orchestrators about workers out of usage; started from
	// ~/.tmux.conf, it lives as long as the tmux server.
	if len(os.Args) > 1 && os.Args[1] == "watch" {
		fs := flag.NewFlagSet("watch", flag.ExitOnError)
		interval := fs.Duration("interval", 30*time.Second, "time between scans")
		_ = fs.Parse(os.Args[2:])
		if err := tmux.Watch(cfg.StateDir, cfg.DataDir, max(*interval, time.Second)); err != nil {
			fmt.Fprintln(os.Stderr, "agent-monitor:", err)
			os.Exit(1)
		}
		return
	}

	// `hook` handles Claude Code, Antigravity, and Codex lifecycle hooks on stdin,
	// writing per-pane/conversation state into STATE_DIR. It exits 0 so hook
	// failures never block an agent turn.
	if len(os.Args) > 1 && os.Args[1] == "hook" {
		argState := ""
		if len(os.Args) > 2 {
			argState = os.Args[2]
		}
		var stdin io.Reader
		if fi, err := os.Stdin.Stat(); err == nil && (fi.Mode()&os.ModeCharDevice) == 0 {
			stdin = os.Stdin
		}
		resp, _ := tmux.HandleHook(cfg.StateDir, cfg.DataDir, argState, stdin, os.Getenv("TMUX_PANE"))
		if resp != "" {
			fmt.Println(resp)
		}
		return
	}

	// `seen [pane_id]` records focus and clears DONE in the pane's window
	// (wired to tmux pane/window/session switch hooks).
	if len(os.Args) > 1 && os.Args[1] == "seen" {
		paneID := ""
		if len(os.Args) > 2 {
			paneID = os.Args[2]
		}
		tmux.RememberPane(paneID)
		_ = tmux.MarkWindowSeen(cfg.StateDir, paneID)
		return
	}

	p := tea.NewProgram(ui.New(cfg), tea.WithAltScreen())
	if _, err := p.Run(); err != nil {
		fmt.Fprintln(os.Stderr, "agent-monitor:", err)
		os.Exit(1)
	}
}

// runWorkflow runs `dispatch <name> [--dir <path>] [--cli claude|agy|codex] [--model <m>] [--effort <l>] [--type <t>] [--mcp <server>]... [--prompt-file <path>]` (prompt from the file, else stdin) or
// `report <done|blocked> <message...>`, `role` or `handoff <name> [--cli] [--model] [--effort]` as the calling tmux pane.
func runWorkflow(dataDir, cmd string, args []string) (string, error) {
	pane, err := tmux.CallerPane()
	if err != nil {
		return "", err
	}
	if cmd == "role" {
		return tmux.Role(dataDir, pane)
	}
	if cmd == "report" {
		if len(args) < 2 {
			return "", fmt.Errorf("usage: agent-monitor report <done|blocked> <message>")
		}
		return tmux.Report(dataDir, pane, args[0], strings.Join(args[1:], " "))
	}
	var name, dir, promptFile string
	var w tmux.Worker
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "--prompt-file" && i+1 < len(args):
			// A file, not stdin, keeps the command one plain line that Codex's
			// and agy's allow rules can match.
			i++
			promptFile = args[i]
		case args[i] == "--dir" && i+1 < len(args):
			i++
			dir = args[i]
		case args[i] == "--mcp" && i+1 < len(args):
			i++
			w.MCP = append(w.MCP, args[i])
		case args[i] == "--cli" && i+1 < len(args):
			i++
			w.CLI = args[i]
		case args[i] == "--model" && i+1 < len(args):
			i++
			w.Model = args[i]
		case args[i] == "--effort" && i+1 < len(args):
			i++
			w.Effort = args[i]
		case args[i] == "--type" && i+1 < len(args):
			i++
			w.Type = args[i]
		case name == "":
			name = args[i]
		default:
			return "", fmt.Errorf("usage: agent-monitor dispatch <name> [--dir <path>] [--cli claude|agy|codex] [--model <model>] [--effort <level>] [--type <task type>] [--mcp <server>]... [--prompt-file <path> | < prompt]")
		}
	}
	if cmd == "handoff" {
		return tmux.Handoff(dataDir, pane, name, w)
	}
	var prompt []byte
	if promptFile != "" {
		prompt, err = os.ReadFile(promptFile)
	} else {
		prompt, err = io.ReadAll(os.Stdin)
	}
	if err != nil {
		return "", err
	}
	if dir != "" {
		if dir, err = filepath.Abs(dir); err != nil {
			return "", err
		}
	}
	return tmux.Dispatch(dataDir, pane, name, dir, string(prompt), w)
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
