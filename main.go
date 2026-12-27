// Command agent-monitor is a Kanban-style TUI for monitoring AI coding agents
// (Claude Code, Antigravity, Gemini CLI, Codex) across tmux or Rex sessions. See
// SPEC.md for the behavioral specification.
package main

import (
	"bytes"
	"cmp"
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

	"github.com/Fenho/agent-monitor-go/internal/setup"
	"github.com/Fenho/agent-monitor-go/internal/tmux"
	"github.com/Fenho/agent-monitor-go/internal/ui"
)

func main() {
	if len(os.Args) > 1 {
		var err error
		switch os.Args[1] {
		case "setup":
			err = setup.Run(os.Args[2:], os.Stdin, os.Stdout)
		case "usage":
			err = setup.Usage()
		case "project":
			var root, file string
			root, file, err = setup.Project()
			if err == nil {
				fmt.Println(root)
				fmt.Println(file)
			}
		default:
			run()
			return
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "agent-monitor:", err)
			os.Exit(1)
		}
		return
	}
	run()
}

func run() {
	root := envStr("DATA_DIR", "")
	cfg := ui.Config{
		StateDir:        envStr("STATE_DIR", "/tmp/claude-agent-states"),
		RefreshInterval: time.Duration(envInt("REFRESH_INTERVAL", 5)) * time.Second,
		DataDir:         root,
		ScorecardPath:   filepath.Join(root, "scorecard.md"),
		NotesCmd:        os.Getenv("NOTES_CMD"),
		Shell:           envStr("SHELL", "/bin/sh"),
		MinColW:         envInt("MIN_COL_W", 22),
	}

	// Leading options: --backend tmux|rex (the detached watch and deliver), and --from
	// <block> --client <app> (the Rex dashboard: where it was opened from).
	var backend, from, client string
	for len(os.Args) > 2 && (os.Args[1] == "--backend" || os.Args[1] == "--from" || os.Args[1] == "--client") {
		switch os.Args[1] {
		case "--backend":
			backend = os.Args[2]
		case "--from":
			from, backend = os.Args[2], "rex"
		case "--client":
			client = os.Args[2]
		}
		os.Args = append(os.Args[:1], os.Args[3:]...)
	}
	cmd := ""
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}
	switch {
	case cmd == "save" || cmd == "restore" || cmd == "seen": // tmux hooks
		backend = "tmux"
	case backend == "":
		backend = tmux.Detect()
	case backend != "tmux" && backend != "rex":
		fmt.Fprintln(os.Stderr, "agent-monitor: --backend tmux or rex")
		os.Exit(2)
	}
	// Each backend prunes records of panes it doesn't see, so Rex keeps its own.
	rexData := filepath.Join(root, "rex")
	rex := tmux.NewRex(rexData, cfg.StateDir, from, client)
	if backend == "rex" {
		tmux.SearchCodex(rex, tmux.NewTmux())
	} else {
		tmux.SearchCodex(tmux.NewTmux(), rex) // listing Rex costs a few rex calls a block
	}
	if backend == "rex" {
		cfg.DataDir = rexData
		tmux.Use(rex)
	}
	dataDir := func() string { // the backend may change: see tmux.ThreadPane
		if tmux.Backend() == "rex" {
			return rexData
		}
		return root
	}

	// `agent-monitor scan` prints discovered agents as JSON and exits — a
	// headless view of the same discovery the TUI uses (handy for debugging
	// and scripting, and runs without a TTY).
	if len(os.Args) > 1 && os.Args[1] == "scan" {
		quests, _, _, err := tmux.Scan(cfg.StateDir, cfg.DataDir)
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
	if len(os.Args) > 1 && (os.Args[1] == "progress" || os.Args[1] == "dispatch" || os.Args[1] == "report" || os.Args[1] == "role" || os.Args[1] == "handoff" || os.Args[1] == "close-planner") {
		out, err := runWorkflow(dataDir, cfg.StateDir, cfg.ScorecardPath, os.Args[1], os.Args[2:])
		if err != nil {
			fmt.Fprintln(os.Stderr, "agent-monitor:", err)
			os.Exit(1)
		}
		fmt.Println(out)
		return
	}

	// `move <tmux session> [--yes]` reopens a tmux session's agents in Rex;
	// see internal/tmux/move.go.
	if len(os.Args) > 1 && os.Args[1] == "move" {
		var session string
		yes := false
		for _, a := range os.Args[2:] {
			switch {
			case a == "--yes":
				yes = true
			case session == "" && !strings.HasPrefix(a, "-"):
				session = a
			default:
				session = ""
			}
		}
		if session == "" || len(os.Args) > 4 {
			fmt.Fprintln(os.Stderr, "usage: agent-monitor move <tmux session> [--yes]")
			os.Exit(2)
		}
		if err := tmux.Move(root, rexData, cfg.StateDir, session, yes, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, "agent-monitor:", err)
			os.Exit(1)
		}
		return
	}

	if cmd == "report-codex" {
		if backend != "rex" || len(os.Args) != 3 || !tmux.ReportCodexBlock(os.Args[2]) {
			fmt.Fprintln(os.Stderr, "no trusted Codex resume report confirmed")
			os.Exit(1)
		}
		return
	}

	// `watch` tells orchestrators about workers out of usage; started from
	// ~/.tmux.conf, or by dispatch under Rex, it lives as long as the server.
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

	// `deliver` types waiting reports into their orchestrators' prompts and
	// exits when none is left; `report` and `watch` start it.
	if cmd == "deliver" {
		if err := tmux.Deliver(cfg.StateDir, cfg.DataDir); err != nil {
			fmt.Fprintln(os.Stderr, "agent-monitor:", err)
			os.Exit(1)
		}
		return
	}

	// `handoff-orchestrator` runs an orchestrator handoff detached from the
	// dashboard popup so closing the popup mid-switch cannot leave two
	// orchestrators or none.
	if cmd == "handoff-orchestrator" {
		if len(os.Args) != 4 {
			fmt.Fprintln(os.Stderr, "usage: agent-monitor handoff-orchestrator <req-file> <res-file>")
			os.Exit(2)
		}
		if err := tmux.ExecOrchestratorHandoff(os.Args[2], os.Args[3]); err != nil {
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
		var payload []byte
		if fi, err := os.Stdin.Stat(); err == nil && (fi.Mode()&os.ModeCharDevice) == 0 {
			payload, _ = io.ReadAll(io.LimitReader(os.Stdin, 1<<20))
			stdin = bytes.NewReader(payload)
		}
		pane := os.Getenv("TMUX_PANE")
		if tmux.Backend() == "rex" {
			pane = os.Getenv("REX_BLOCK")
		}
		if argState == "codex" {
			var p struct {
				SessionID string `json:"session_id"`
			}
			_ = json.Unmarshal(payload, &p)
			pane = tmux.CodexHookPane(cmp.Or(p.SessionID, os.Getenv("CODEX_THREAD_ID")), pane)
		}
		resp, _ := tmux.HandleHook(cfg.StateDir, dataDir(), argState, stdin, pane)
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

// runWorkflow runs, as the calling pane, `dispatch <name> [--dir <path>] [--cli claude|agy|codex] [--model <m>] [--effort <l>] [--type <t>] [--planner <m>] [--mcp <server>]... [--prompt-file <path>]` (prompt from the file, else stdin) or
// `report <done|blocked> <message...>`, `role`, `close-planner <task>` or `handoff <name> [--cli] [--model] [--effort]`.
func runWorkflow(dataDirOf func() string, stateDir, scorecard, cmd string, args []string) (string, error) {
	pane, err := tmux.CallerPane()
	if err != nil {
		return "", err
	}
	if cmd == "progress" {
		return tmux.Progress(scorecard, pane, args)
	}
	dataDir := dataDirOf()
	if cmd == "close-planner" {
		if len(args) != 1 {
			return "", fmt.Errorf("usage: agent-monitor close-planner <task>")
		}
		return tmux.ClosePlanner(dataDir, stateDir, scorecard, pane, args[0])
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
		case args[i] == "--planner" && i+1 < len(args):
			i++
			w.Planner = args[i]
		case name == "":
			name = args[i]
		default:
			return "", fmt.Errorf("usage: agent-monitor dispatch <name> [--dir <path>] [--cli claude|agy|codex] [--model <model>] [--effort <level>] [--type <task type>] [--planner <model>] [--mcp <server>]... [--prompt-file <path> | < prompt]")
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
