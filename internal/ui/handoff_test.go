package ui

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/Fenho/agent-monitor-go/internal/agent"
	"github.com/Fenho/agent-monitor-go/internal/tmux"
)

func keyMsg(k string) tea.KeyMsg {
	switch k {
	case "esc":
		return tea.KeyMsg{Type: tea.KeyEsc}
	case "enter":
		return tea.KeyMsg{Type: tea.KeyEnter}
	case "up":
		return tea.KeyMsg{Type: tea.KeyUp}
	case "down":
		return tea.KeyMsg{Type: tea.KeyDown}
	case "backspace":
		return tea.KeyMsg{Type: tea.KeyBackspace}
	case "ctrl+c":
		return tea.KeyMsg{Type: tea.KeyCtrlC}
	default:
		return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)}
	}
}

func runCmdMsgs(m Model, cmd tea.Cmd) Model {
	if cmd == nil {
		return m
	}
	msg := cmd()
	if msg == nil {
		return m
	}
	if batch, ok := msg.(tea.BatchMsg); ok {
		for _, c := range batch {
			m = runCmdMsgs(m, c)
		}
		return m
	}
	next, _ := m.Update(msg)
	return next.(Model)
}

func TestHandoffKeyOnlyOnOrchestrators(t *testing.T) {
	cfg := Config{
		DataDir:       t.TempDir(),
		InstalledCLIs: func() []string { return []string{"claude", "codex", "agy"} },
		ReadUsage:     func(context.Context) ([]byte, error) { return []byte("[]"), nil },
		InspectOrchestrator: func(a agent.Agent) tmux.OrchestratorInfo {
			return tmux.OrchestratorInfo{FromCLI: "codex"}
		},
	}
	m := New(cfg)
	m.w, m.h, m.loaded = 100, 30, true
	m.free = []agent.Project{{Session: "idle-proj"}}
	m.projects = []agent.Project{{
		Session: "proj",
		Agents: []agent.Agent{
			{PaneID: "%1", Kind: agent.KindCodex, Session: "proj", Label: "orch"},
			{PaneID: "%2", Kind: agent.KindClaude, Session: "proj", Label: "worker"},
			{PaneID: "%3", Kind: agent.KindClaude, Session: "proj", Label: "stand"},
			{PaneID: "", Kind: agent.KindClaude, Session: "proj", Label: "bg", Background: true},
			{PaneID: "%4", Kind: agent.KindClaude, Session: "proj", Label: "bg-att", Background: true},
		},
	}}
	m.stages["%1"] = agent.Orchestrator
	m.stages["%3"] = agent.Standing
	m.stages["%4"] = agent.Orchestrator // even if marked, background agents aren't handed off

	// FREE row
	m.row, m.col = 0, 0
	next, cmd := m.Update(keyMsg("H"))
	if m = next.(Model); m.handoff != nil || cmd != nil {
		t.Fatal("H opened on FREE row")
	}

	// STANDING row
	m.selectPane("%3")
	next, cmd = m.Update(keyMsg("H"))
	if m = next.(Model); m.handoff != nil || cmd != nil {
		t.Fatal("H opened on standing agent")
	}

	// BACKGROUND row (detached)
	m.row, m.col = 2, 0
	next, cmd = m.Update(keyMsg("H"))
	if m = next.(Model); m.handoff != nil || cmd != nil {
		t.Fatal("H opened on detached background job")
	}

	// Attached background job
	m.selectPane("%4")
	next, cmd = m.Update(keyMsg("H"))
	if m = next.(Model); m.handoff != nil || cmd != nil {
		t.Fatal("H opened on attached background job")
	}

	// Worker card
	m.selectPane("%2")
	next, cmd = m.Update(keyMsg("H"))
	if m = next.(Model); m.handoff != nil || cmd != nil {
		t.Fatal("H opened on worker")
	}

	// Orchestrator card -> opens at once!
	m.selectPane("%1")
	next, cmd = m.Update(keyMsg("H"))
	if m = next.(Model); m.handoff == nil || cmd == nil {
		t.Fatal("H did not open on orchestrator")
	}
}

func TestHandoffListOpensAtOnceAndFillsUsage(t *testing.T) {
	release := make(chan struct{})
	cfg := Config{
		DataDir:       t.TempDir(),
		InstalledCLIs: func() []string { return []string{"claude", "codex", "agy"} },
		ReadUsage: func(context.Context) ([]byte, error) {
			<-release
			return json.Marshal([]usageRow{
				limit("claude", "5h", 82, 3*time.Hour, 0),
				limit("claude", "week", 91, 48*time.Hour, 0),
				limit("codex", "5h", 5, time.Hour, 0),
				limit("agy gemini", "5h", 94, time.Hour, 0),
			})
		},
		InspectOrchestrator: func(a agent.Agent) tmux.OrchestratorInfo {
			return tmux.OrchestratorInfo{FromCLI: "codex", ConvFile: "/tmp/rollout.jsonl"}
		},
	}
	m := New(cfg)
	m.w, m.h, m.loaded = 100, 30, true
	m.projects = []agent.Project{{
		Session: "demo",
		Agents:  []agent.Agent{{PaneID: "%1", Kind: agent.KindCodex, Session: "demo", Label: "main"}},
	}}
	m.stages["%1"] = agent.Orchestrator
	m.selectPane("%1")

	// Pre-populate cached usage for claude to confirm already-known usage shows immediately.
	m.gotUsage(usageMsg{rows: []usageRow{limit("claude", "5h", 77, 2*time.Hour, 0)}})

	next, cmd := m.Update(keyMsg("H"))
	m = next.(Model)
	if m.handoff == nil || cmd == nil {
		t.Fatal("picker did not open immediately")
	}
	// List opens at once with installed CLIs, already-known usage, and reading indicator.
	before := ansi.Strip(m.View())
	for _, want := range []string{"HAND OFF ORCHESTRATOR", "demo", "claude", "codex", "agy", "(current)", "77%", "reading usage…"} {
		if !strings.Contains(before, want) {
			t.Errorf("initial picker missing %q:\n%s", want, before)
		}
	}
	// Default selection skips current CLI (codex) and picks claude.
	if m.handoff.targetCLI() != "claude" {
		t.Fatalf("initial target = %q, want claude", m.handoff.targetCLI())
	}

	// Run the async batch commands in background, release usage, and feed results into Update.
	batch := cmd().(tea.BatchMsg)
	msgs := make(chan tea.Msg, len(batch))
	for _, c := range batch {
		go func(c tea.Cmd) { msgs <- c() }(c)
	}
	close(release)
	for range batch {
		next, _ = m.Update(<-msgs)
		m = next.(Model)
	}

	after := ansi.Strip(m.View())
	for _, want := range []string{"82%", "91%", "5% !", "Gemini 5h 94%"} {
		if !strings.Contains(after, want) {
			t.Errorf("updated picker missing %q:\n%s", want, after)
		}
	}

	// Navigation and Esc cancel.
	next, _ = m.Update(keyMsg("j"))
	m = next.(Model)
	if m.handoff.targetCLI() != "codex" {
		t.Fatalf("after j: %q, want codex", m.handoff.targetCLI())
	}
	next, _ = m.Update(keyMsg("esc"))
	m = next.(Model)
	if m.handoff != nil {
		t.Fatal("esc did not cancel picker")
	}
}

func TestHandoffConfirmCancelAndResumeCommand(t *testing.T) {
	called := 0
	var gotCLI string
	var gotForce bool
	cfg := Config{
		DataDir:       t.TempDir(),
		InstalledCLIs: func() []string { return []string{"claude", "codex"} },
		ReadUsage:     func(context.Context) ([]byte, error) { return []byte("[]"), nil },
		InspectOrchestrator: func(a agent.Agent) tmux.OrchestratorInfo {
			return tmux.OrchestratorInfo{
				FromCLI:   "codex",
				ConvFile:  "/tmp/codex/rollout-123.jsonl",
				ResumeCmd: "cd '/work' && codex resume -- 'thr-123'",
			}
		},
		HandoffOrchestrator: func(_, _ string, a agent.Agent, cli string, force bool) (tmux.OrchestratorHandoffResult, error) {
			called++
			gotCLI, gotForce = cli, force
			return tmux.OrchestratorHandoffResult{
				OldPane:   a.PaneID,
				NewPane:   "%9",
				FromCLI:   "codex",
				ToCLI:     cli,
				ResumeCmd: "cd '/work' && codex resume -- 'thr-123'",
			}, nil
		},
	}
	m := New(cfg)
	m.w, m.h, m.loaded = 120, 30, true
	m.projects = []agent.Project{{
		Session: "demo",
		Agents:  []agent.Agent{{PaneID: "%1", Kind: agent.KindCodex, Session: "demo", Label: "main"}},
	}}
	m.stages["%1"] = agent.Orchestrator
	m.selectPane("%1")

	// Open picker and finish inspect/usage.
	next, cmd := m.Update(keyMsg("H"))
	m = runCmdMsgs(next.(Model), cmd)

	// Enter -> confirm screen shows conversation path & one-line provider notice.
	next, _ = m.Update(keyMsg("enter"))
	m = next.(Model)
	view := ansi.Strip(m.View())
	for _, want := range []string{
		"codex → claude",
		"default model & effort",
		"/tmp/codex/rollout-123.jsonl",
		"claude's provider will read the old conversation.",
		"y confirm",
	} {
		if !strings.Contains(view, want) {
			t.Errorf("confirm screen missing %q:\n%s", want, view)
		}
	}

	// n cancels without calling HandoffOrchestrator.
	next, _ = m.Update(keyMsg("n"))
	m = next.(Model)
	if m.handoff != nil || called != 0 {
		t.Fatalf("cancel failed: handoff=%v called=%d", m.handoff, called)
	}

	// Open again, confirm with y -> runs handoff, shows resume command in footer.
	next, cmd = m.Update(keyMsg("H"))
	m = runCmdMsgs(next.(Model), cmd)
	next, _ = m.Update(keyMsg("enter"))
	m = next.(Model)
	next, cmd = m.Update(keyMsg("y"))
	m = next.(Model)
	if m.handoff == nil || m.handoff.step != handoffRunning || cmd == nil {
		t.Fatal("y did not start handoff")
	}
	next, _ = m.Update(cmd())
	m = next.(Model)
	if called != 1 || gotCLI != "claude" || gotForce {
		t.Fatalf("called=%d cli=%q force=%v", called, gotCLI, gotForce)
	}
	if m.handoff != nil {
		t.Fatal("handoff modal still open after completion")
	}
	if !strings.Contains(ansi.Strip(m.View()), "cd '/work' && codex resume -- 'thr-123'") {
		t.Fatalf("dashboard does not show resume command:\n%s", ansi.Strip(m.View()))
	}
	if m.pendingSelect != "%9" {
		t.Fatalf("pendingSelect = %q, want %%9", m.pendingSelect)
	}
}

func TestHandoffConfirmSaysWhenNoConversationFileFound(t *testing.T) {
	cfg := Config{
		DataDir:       t.TempDir(),
		InstalledCLIs: func() []string { return []string{"claude", "codex"} },
		ReadUsage:     func(context.Context) ([]byte, error) { return []byte("[]"), nil },
		InspectOrchestrator: func(a agent.Agent) tmux.OrchestratorInfo {
			return tmux.OrchestratorInfo{FromCLI: "codex"} // no ConvFile
		},
	}
	m := New(cfg)
	m.w, m.h, m.loaded = 100, 30, true
	m.projects = []agent.Project{{
		Session: "proj",
		Agents:  []agent.Agent{{PaneID: "%1", Kind: agent.KindCodex, Session: "proj", Label: "main"}},
	}}
	m.stages["%1"] = agent.Orchestrator
	m.selectPane("%1")

	next, cmd := m.Update(keyMsg("H"))
	m = runCmdMsgs(next.(Model), cmd)
	next, _ = m.Update(keyMsg("enter"))
	m = next.(Model)
	view := ansi.Strip(m.View())
	if !strings.Contains(view, "No old conversation file found") {
		t.Fatalf("confirm screen should say no conversation file found:\n%s", view)
	}
}

func TestHandoffBusyAsksSecondTime(t *testing.T) {
	var forces []bool
	cfg := Config{
		DataDir:       t.TempDir(),
		InstalledCLIs: func() []string { return []string{"claude", "codex"} },
		ReadUsage:     func(context.Context) ([]byte, error) { return []byte("[]"), nil },
		InspectOrchestrator: func(a agent.Agent) tmux.OrchestratorInfo {
			return tmux.OrchestratorInfo{FromCLI: "codex"}
		},
		HandoffOrchestrator: func(_, _ string, a agent.Agent, cli string, force bool) (tmux.OrchestratorHandoffResult, error) {
			forces = append(forces, force)
			if !force {
				return tmux.OrchestratorHandoffResult{}, &tmux.OrchestratorBusyError{
					Reason: "the orchestrator's prompt has typed text",
					Loss:   "anything typed or running in that tab will be lost",
				}
			}
			return tmux.OrchestratorHandoffResult{OldPane: a.PaneID, NewPane: "%9", FromCLI: "codex", ToCLI: cli}, nil
		},
	}
	m := New(cfg)
	m.w, m.h, m.loaded = 100, 30, true
	m.projects = []agent.Project{{
		Session: "proj",
		Agents:  []agent.Agent{{PaneID: "%1", Kind: agent.KindCodex, Session: "proj", Label: "main"}},
	}}
	m.stages["%1"] = agent.Orchestrator
	m.selectPane("%1")

	next, cmd := m.Update(keyMsg("H"))
	m = runCmdMsgs(next.(Model), cmd)
	next, _ = m.Update(keyMsg("enter"))
	m = next.(Model)
	next, cmd = m.Update(keyMsg("y"))
	m = next.(Model)
	// First attempt returns busy error -> dashboard stays open, explains why and what is lost, asks a second time.
	next, _ = m.Update(cmd())
	m = next.(Model)
	if m.handoff == nil || m.handoff.step != handoffForceConfirm {
		t.Fatalf("expected force confirm step, got %+v", m.handoff)
	}
	view := ansi.Strip(m.View())
	for _, want := range []string{"the orchestrator's prompt has typed text", "anything typed or running in that tab will be lost", "Hand off anyway?", "y confirm anyway"} {
		if !strings.Contains(view, want) {
			t.Errorf("force confirm screen missing %q:\n%s", want, view)
		}
	}

	// Cancelling on the second confirmation does nothing.
	next, _ = m.Update(keyMsg("n"))
	m = next.(Model)
	if m.handoff != nil || len(forces) != 1 {
		t.Fatalf("cancel on busy prompt failed: handoff=%v forces=%v", m.handoff, forces)
	}

	// Open again, hit busy refusal, then confirm a second time with y (force=true).
	next, cmd = m.Update(keyMsg("H"))
	m = runCmdMsgs(next.(Model), cmd)
	next, _ = m.Update(keyMsg("enter"))
	m = next.(Model)
	next, cmd = m.Update(keyMsg("y"))
	m = next.(Model)
	next, _ = m.Update(cmd())
	m = next.(Model)
	next, cmd = m.Update(keyMsg("y"))
	m = next.(Model)
	next, _ = m.Update(cmd())
	m = next.(Model)
	if len(forces) != 3 || forces[0] != false || forces[1] != false || forces[2] != true {
		t.Fatalf("forces = %v, want [false false true]", forces)
	}
	if m.handoff != nil || m.saveErr != nil {
		t.Fatalf("after second confirm: handoff=%v err=%v", m.handoff, m.saveErr)
	}
}

func TestHandoffShowsErrorOnFailure(t *testing.T) {
	cfg := Config{
		DataDir:       t.TempDir(),
		InstalledCLIs: func() []string { return []string{"claude", "codex"} },
		ReadUsage:     func(context.Context) ([]byte, error) { return []byte("[]"), nil },
		InspectOrchestrator: func(a agent.Agent) tmux.OrchestratorInfo {
			return tmux.OrchestratorInfo{FromCLI: "codex"}
		},
		HandoffOrchestrator: func(_, _ string, _ agent.Agent, _ string, _ bool) (tmux.OrchestratorHandoffResult, error) {
			return tmux.OrchestratorHandoffResult{}, errors.New("claude did not start in tmux window \"main\"")
		},
	}
	m := New(cfg)
	m.w, m.h, m.loaded = 100, 30, true
	m.projects = []agent.Project{{
		Session: "proj",
		Agents:  []agent.Agent{{PaneID: "%1", Kind: agent.KindCodex, Session: "proj", Label: "main"}},
	}}
	m.stages["%1"] = agent.Orchestrator
	m.selectPane("%1")

	next, cmd := m.Update(keyMsg("H"))
	m = runCmdMsgs(next.(Model), cmd)
	next, _ = m.Update(keyMsg("enter"))
	m = next.(Model)
	next, cmd = m.Update(keyMsg("y"))
	m = next.(Model)
	next, _ = m.Update(cmd())
	m = next.(Model)
	if m.handoff != nil {
		t.Fatal("modal did not close on hard error")
	}
	if m.saveErr == nil || !strings.Contains(ansi.Strip(m.View()), "claude did not start") {
		t.Fatalf("error not shown in dashboard footer:\n%s", ansi.Strip(m.View()))
	}
}

func TestHandoffRunningIgnoresCtrlCAndQ(t *testing.T) {
	cfg := Config{
		DataDir:       t.TempDir(),
		InstalledCLIs: func() []string { return []string{"claude", "codex"} },
		ReadUsage:     func(context.Context) ([]byte, error) { return []byte("[]"), nil },
		InspectOrchestrator: func(a agent.Agent) tmux.OrchestratorInfo {
			return tmux.OrchestratorInfo{FromCLI: "codex"}
		},
		HandoffOrchestrator: func(_, _ string, a agent.Agent, cli string, _ bool) (tmux.OrchestratorHandoffResult, error) {
			return tmux.OrchestratorHandoffResult{OldPane: a.PaneID, NewPane: "%9", FromCLI: "codex", ToCLI: cli}, nil
		},
	}
	m := New(cfg)
	m.w, m.h, m.loaded = 100, 30, true
	m.projects = []agent.Project{{
		Session: "proj",
		Agents:  []agent.Agent{{PaneID: "%1", Kind: agent.KindCodex, Session: "proj", Label: "main"}},
	}}
	m.stages["%1"] = agent.Orchestrator
	m.selectPane("%1")

	next, cmd := m.Update(keyMsg("H"))
	m = runCmdMsgs(next.(Model), cmd)
	next, _ = m.Update(keyMsg("enter"))
	m = next.(Model)
	next, runCmd := m.Update(keyMsg("y"))
	m = next.(Model)
	if m.handoff == nil || m.handoff.step != handoffRunning || runCmd == nil {
		t.Fatal("handoff did not enter running state")
	}

	// While running, ctrl+c, q, and esc must all be ignored (no tea.Quit!).
	for _, k := range []string{"ctrl+c", "q", "esc"} {
		next, kcmd := m.Update(keyMsg(k))
		m = next.(Model)
		if kcmd != nil || m.exiting || m.handoff == nil || m.handoff.step != handoffRunning {
			t.Fatalf("%s during handoffRunning: cmd=%v exiting=%v handoff=%+v", k, kcmd, m.exiting, m.handoff)
		}
	}

	// Once handoffDoneMsg arrives, modal closes and q works again.
	next, _ = m.Update(runCmd())
	m = next.(Model)
	if m.handoff != nil {
		t.Fatal("handoff modal did not close after completion")
	}
	next, qcmd := m.Update(keyMsg("q"))
	m = next.(Model)
	if qcmd == nil || qcmd() != (tea.QuitMsg{}) {
		t.Fatal("q did not quit after handoff finished")
	}
}

func TestHandoffBusySecondConfirmAlwaysWarnsTypedOrRunningLost(t *testing.T) {
	for _, reason := range []string{
		"the orchestrator pane is in copy mode",
		"the orchestrator is still working",
		"cannot read the orchestrator's input box",
	} {
		t.Run(reason, func(t *testing.T) {
			cfg := Config{
				DataDir:       t.TempDir(),
				InstalledCLIs: func() []string { return []string{"claude", "codex"} },
				ReadUsage:     func(context.Context) ([]byte, error) { return []byte("[]"), nil },
				InspectOrchestrator: func(a agent.Agent) tmux.OrchestratorInfo {
					return tmux.OrchestratorInfo{FromCLI: "codex"}
				},
				HandoffOrchestrator: func(_, _ string, _ agent.Agent, _ string, _ bool) (tmux.OrchestratorHandoffResult, error) {
					return tmux.OrchestratorHandoffResult{}, &tmux.OrchestratorBusyError{Reason: reason}
				},
			}
			m := New(cfg)
			m.w, m.h, m.loaded = 100, 30, true
			m.projects = []agent.Project{{
				Session: "proj",
				Agents:  []agent.Agent{{PaneID: "%1", Kind: agent.KindCodex, Session: "proj", Label: "main"}},
			}}
			m.stages["%1"] = agent.Orchestrator
			m.selectPane("%1")

			next, cmd := m.Update(keyMsg("H"))
			m = runCmdMsgs(next.(Model), cmd)
			next, _ = m.Update(keyMsg("enter"))
			m = next.(Model)
			next, cmd = m.Update(keyMsg("y"))
			m = next.(Model)
			next, _ = m.Update(cmd())
			m = next.(Model)
			view := ansi.Strip(m.View())
			for _, want := range []string{reason, "anything typed or running in that tab will be lost", "Hand off anyway?"} {
				if !strings.Contains(view, want) {
					t.Errorf("second confirm missing %q:\n%s", want, view)
				}
			}
		})
	}
}

// Item 3: on tmux, pressing o or s before the board has scanned a new pane from
// a handoff must NOT erase the unseen pane's role on disk.
func TestRoleToggleOnTmuxKeepsUnseenNewPaneRole(t *testing.T) {
	tmux.Use(tmux.NewTmux())
	cfg := Config{DataDir: t.TempDir()}
	// Disk has %9 (new orchestrator from a handoff the board hasn't scanned yet).
	if err := agent.WriteStages(stagesPath(cfg), map[string]agent.Role{"%9": agent.Orchestrator}); err != nil {
		t.Fatal(err)
	}
	m := New(cfg)
	m.loaded = true
	m.live = []string{"%1", "%2"} // stale snapshot without %9
	m.projects = []agent.Project{
		{Session: "p1", Agents: []agent.Agent{{PaneID: "%1", Label: "old"}}},
		{Session: "p2", Agents: []agent.Agent{{PaneID: "%2", Label: "w2"}}},
	}

	// Press o on %2 (p2): %9's role must stay on disk.
	m.selectPane("%2")
	next, _ := m.Update(keyMsg("o"))
	m = next.(Model)
	got := agent.LoadStages(stagesPath(cfg))
	if got["%9"] != agent.Orchestrator || got["%2"] != agent.Orchestrator {
		t.Fatalf("after o on %%2: stages = %v, want %%9=ORCHESTRATOR and %%2=ORCHESTRATOR", got)
	}

	// Press s on %2: %9's role must still stay on disk.
	next, _ = m.Update(keyMsg("s"))
	m = next.(Model)
	got = agent.LoadStages(stagesPath(cfg))
	if got["%9"] != agent.Orchestrator || got["%2"] != agent.Standing {
		t.Fatalf("after s on %%2: stages = %v, want %%9=ORCHESTRATOR and %%2=STANDING", got)
	}
}

// On tmux, refreshing keeps a role whose agent quit while its pane still
// exists (even when no agents are running), and drops roles of gone panes.
func TestTmuxRefreshKeepsRoleWithoutAgentAndDropsGonePane(t *testing.T) {
	tmux.Use(tmux.NewTmux())
	t.Cleanup(func() { tmux.Use(tmux.NewTmux()) })

	bin := t.TempDir()
	panesFile := filepath.Join(bin, "panes.txt")
	psFile := filepath.Join(bin, "ps.txt")
	tmuxScript := "#!/bin/sh\n" +
		"case \"$1\" in\n" +
		"  list-panes) cat '" + panesFile + "' ;;\n" +
		"  capture-pane) printf '> \\n' ;;\n" +
		"  *) exit 0 ;;\n" +
		"esac\n"
	psScript := "#!/bin/sh\ncat '" + psFile + "'\n"
	if err := os.WriteFile(filepath.Join(bin, "tmux"), []byte(tmuxScript), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "ps"), []byte(psScript), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())

	cfg := Config{DataDir: t.TempDir(), StateDir: t.TempDir()}
	// %1: pane exists with only a shell (agent quit); %2: pane exists with claude; %3: pane gone.
	if err := os.WriteFile(panesFile, []byte(
		"%1\t101\tproj\t1\tmain\tzsh\t/tmp\t0\tzsh\t1\t1\t\t0\n"+
			"%2\t102\tproj\t2\tw1\tclaude\t/tmp\t0\tClaude\t1\t0\t\t0\n",
	), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(psFile, []byte("101 1 -zsh\n102 1 claude\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := agent.WriteStages(stagesPath(cfg), map[string]agent.Role{
		"%1": agent.Orchestrator,
		"%2": agent.Standing,
		"%3": agent.Orchestrator,
	}); err != nil {
		t.Fatal(err)
	}

	m := New(cfg)
	msg := m.refresh()().(refreshedMsg)
	if msg.err != nil {
		t.Fatalf("refresh: %v", msg.err)
	}
	got := agent.LoadStages(stagesPath(cfg))
	if got["%1"] != agent.Orchestrator || got["%2"] != agent.Standing || got["%3"] != agent.Worker {
		t.Fatalf("stages after refresh (with another agent) = %v, want %%1=ORCHESTRATOR %%2=STANDING and %%3 dropped", got)
	}

	// Even when NO agent runs in any pane, %1 (shell pane) keeps its role and gone %4 drops.
	if err := os.WriteFile(panesFile, []byte("%1\t101\tproj\t1\tmain\tzsh\t/tmp\t0\tzsh\t1\t1\t\t0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(psFile, []byte("101 1 -zsh\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := agent.WriteStages(stagesPath(cfg), map[string]agent.Role{
		"%1": agent.Orchestrator,
		"%4": agent.Standing,
	}); err != nil {
		t.Fatal(err)
	}
	msg = m.refresh()().(refreshedMsg)
	if msg.err != nil {
		t.Fatalf("refresh (no agents): %v", msg.err)
	}
	got = agent.LoadStages(stagesPath(cfg))
	if got["%1"] != agent.Orchestrator || got["%4"] != agent.Worker {
		t.Fatalf("stages after refresh (no agents) = %v, want %%1=ORCHESTRATOR and %%4 dropped", got)
	}
}
