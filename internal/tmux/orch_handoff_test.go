package tmux

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Fenho/agent-monitor-go/internal/agent"
	"github.com/Fenho/agent-monitor-go/internal/state"
)

type handoffPane struct {
	id         string
	sessionKey string
	session    string
	window     string
	dir        string
	pid        string
	cmd        string
	screen     string
	box        string
	copyMode   bool
}

// orchFakeMux simulates either tmux or Rex for orchestrator handoff tests,
// tracking every newWindow, restart, close, typeText, and enter call.
type orchFakeMux struct {
	Mux
	mu         sync.Mutex
	name       string
	panes      map[string]*handoffPane
	nextID     int
	restarted  bool
	opened     []string // "key|window|dir|cmd"
	closed     []string
	failNewWin error
	failClose  map[string]error
	sent       []string
	keys       []string
	onType     func()
	onEnter    func()
	closeHook  func(id string)
}

func newOrchFakeMux(backend string) *orchFakeMux {
	return &orchFakeMux{
		name:      backend,
		panes:     map[string]*handoffPane{},
		failClose: map[string]error{},
	}
}

func (m *orchFakeMux) addPane(p *handoffPane) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.panes[p.id] = p
}

func (m *orchFakeMux) Name() string { return m.name }
func (m *orchFakeMux) alive() bool  { return true }

func (m *orchFakeMux) listPanes() ([]pane, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var ps []pane
	idx := 0
	for _, p := range m.panes {
		ps = append(ps, pane{
			id:          p.id,
			pid:         p.pid,
			session:     p.session,
			sessionKey:  p.sessionKey,
			windowIndex: "1",
			windowName:  p.window,
			paneIndex:   "0",
			path:        p.dir,
		})
		idx++
	}
	return ps, nil
}

func (m *orchFakeMux) captureStyled(id string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.panes[id]
	if p == nil {
		return ""
	}
	if p.screen != "" {
		return p.screen
	}
	if classifyCmd(p.cmd) == agent.KindCodex {
		return ohCodexScreen(p.box)
	}
	if classifyCmd(p.cmd) == agent.KindAntigravity {
		return ohAgyScreen(p.box)
	}
	return ohClaudeScreen(p.box)
}

func (m *orchFakeMux) capture(id string) string {
	var b strings.Builder
	for _, l := range parseStyled(m.captureStyled(id)) {
		b.WriteString(l.String() + "\n")
	}
	return b.String()
}

func (m *orchFakeMux) front(id string) (string, string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.panes[id]
	if p == nil {
		return "", "", errors.New("pane gone")
	}
	return p.pid, p.cmd, nil
}

func (m *orchFakeMux) sessionOf(id string) (string, string, error) {
	key, name, _, err := m.locate(id)
	return key, name, err
}

func (m *orchFakeMux) locate(id string) (string, string, string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.panes[id]
	if p == nil {
		return "", "", "", errors.New("pane not found")
	}
	return p.sessionKey, p.session, p.window, nil
}

func (m *orchFakeMux) sessionPanes(key string) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var ids []string
	for _, p := range m.panes {
		if p.sessionKey == key {
			ids = append(ids, p.id)
		}
	}
	slices.Sort(ids)
	return ids, nil
}

func (m *orchFakeMux) newWindow(key, name, dir string, cmd ...string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.failNewWin != nil {
		return "", m.failNewWin
	}
	m.nextID++
	id := "%10"
	if m.name == "rex" {
		id = "block:new-10"
	}
	if m.nextID > 1 {
		if m.name == "rex" {
			id = "block:new-" + string(rune('0'+m.nextID))
		} else {
			id = "%1" + string(rune('0'+m.nextID))
		}
	}
	cmdline := strings.Join(cmd, " ")
	m.opened = append(m.opened, key+"|"+name+"|"+dir+"|"+cmdline)
	first, _, _ := strings.Cut(strings.TrimPrefix(cmdline, "command "), " ")
	cli := "claude"
	switch first {
	case "codex":
		cli = "codex"
	case "agy":
		cli = "agy"
	}
	m.panes[id] = &handoffPane{
		id:         id,
		sessionKey: key,
		session:    "proj",
		window:     name,
		dir:        dir,
		pid:        "501",
		cmd:        cli,
	}
	return id, nil
}

func (m *orchFakeMux) restart(id, dir, cmd string) (string, *agent.Report, error) {
	m.mu.Lock()
	m.restarted = true
	m.mu.Unlock()
	return "", nil, errors.New("restart must not be used for orchestrator handoff")
}

func (m *orchFakeMux) close(id string) error {
	m.mu.Lock()
	if err := m.failClose[id]; err != nil {
		m.mu.Unlock()
		return err
	}
	m.closed = append(m.closed, id)
	delete(m.panes, id)
	hook := m.closeHook
	m.mu.Unlock()
	if hook != nil {
		hook(id)
	}
	return nil
}

func (m *orchFakeMux) panePID(id string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.panes[id]
	if p == nil {
		return "", errors.New("pane gone")
	}
	return p.pid, nil
}

func (m *orchFakeMux) busy(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.panes[id]
	return p != nil && p.copyMode
}

func (m *orchFakeMux) typeText(id, text string) (string, error) {
	m.mu.Lock()
	p := m.panes[id]
	if p == nil {
		m.mu.Unlock()
		return "", errNotAgent
	}
	m.keys = append(m.keys, text)
	p.box += text
	pid := p.pid
	onType := m.onType
	m.mu.Unlock()
	if onType != nil && strings.HasPrefix(text, "[report]") {
		onType()
	}
	return pid, nil
}

func (m *orchFakeMux) enter(id, pid string) error {
	m.mu.Lock()
	p := m.panes[id]
	if p == nil || p.pid != pid {
		m.mu.Unlock()
		return errNotAgent
	}
	m.sent = append(m.sent, strings.TrimSpace(p.box))
	p.box = ""
	onEnter := m.onEnter
	m.mu.Unlock()
	if onEnter != nil {
		onEnter()
	}
	return nil
}

func ohClaudeScreen(box string) string {
	r := strings.Repeat("─", 60)
	foot := "\x1b[39m  \x1b[38;5;39m~/work \x1b[38;5;213mModel\x1b[39m\n  \x1b[38;5;248m-- INSERT -- ⏸ manual mode on\x1b[39m\n"
	return "\x1b[38;5;248m⏺\x1b[39m All done.\n\n\x1b[38;5;244m" + r + "\n\x1b[39m❯\u00a0" + box + "\n\x1b[38;5;244m" + r + "\n" + foot
}

func ohCodexScreen(box string) string {
	r := strings.Repeat("─", 60)
	foot := "\x1b[39m  \x1b[38;5;223mModel low\x1b[39m · \x1b[38;5;151m~/work\x1b[39m\n  \x1b[1m←\x1b[0m for agents · \x1b[1m?\x1b[0m for shortcuts\n"
	return "• All done.\n\n\x1b[38;5;244m" + r + "\n\x1b[1m\x1b[39m›\x1b[0m " + box + "\n\x1b[38;5;244m" + r + "\n" + foot
}

func ohAgyScreen(box string) string {
	r := strings.Repeat("─", 60)
	foot := "\x1b[1m\x1b[38;5;103m-- INSERT --\x1b[0m \x1b[38;5;103m? for shortcuts\x1b[39m          \x1b[38;5;215mauto\x1b[38;5;103m · Model · medium\n"
	return "  All done.\n\n\x1b[38;5;239m" + r + "\n\x1b[38;5;111m>\x1b[39m " + box + "\n\x1b[38;5;239m" + r + "\n" + foot
}

func setupOrchHandoffTest(t *testing.T, backend string) (*orchFakeMux, string, string, string, *int, *[]string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude"))
	t.Setenv("CODEX_HOME", filepath.Join(home, ".codex"))
	t.Setenv("ANTIGRAVITY_CLI_DIR", filepath.Join(home, ".gemini", "antigravity-cli"))

	dataDir := t.TempDir()
	stateDir := t.TempDir()
	workDir := t.TempDir()
	m := newOrchFakeMux(backend)

	oldMux := mux
	oldWait := waitOrchestrator
	oldWatch := startWatch
	oldDeliver := startDeliver
	oldLockWait := handoffLockWait
	oldLockPoll := handoffLockPoll
	oldSettle := handoffSettle
	oldMove := movePaneRecords
	oldKeyDelay := keyDelay
	oldSubmit := submitDelay

	watched := 0
	var delivered []string
	Use(m)
	waitOrchestrator = func(_ Mux, id string, kind agent.Kind) (string, bool) {
		pid, cmd, err := m.front(id)
		return pid, err == nil && classifyCmd(cmd) == kind
	}
	startWatch = func() { watched++ }
	startDeliver = func(b string) { delivered = append(delivered, b) }
	handoffLockWait = 300 * time.Millisecond
	handoffLockPoll = 5 * time.Millisecond
	handoffSettle = 0
	movePaneRecords = agent.MovePane
	keyDelay = 0
	submitDelay = 0

	t.Cleanup(func() {
		Use(oldMux)
		waitOrchestrator = oldWait
		startWatch = oldWatch
		startDeliver = oldDeliver
		handoffLockWait = oldLockWait
		handoffLockPoll = oldLockPoll
		handoffSettle = oldSettle
		movePaneRecords = oldMove
		keyDelay = oldKeyDelay
		submitDelay = oldSubmit
	})

	return m, stateDir, dataDir, workDir, &watched, &delivered
}

func TestOrchestratorHandoffMovesRoleRecordsAndWaitingReport(t *testing.T) {
	for _, backend := range []string{"tmux", "rex"} {
		t.Run(backend, func(t *testing.T) {
			f := newFake(t)
			f.on("ps", "-axo", "101 1 claude\\n102 1 claude\\n103 1 zsh\\n501 1 codex\\n")
			m, stateDir, dataDir, workDir, watched, delivered := setupOrchHandoffTest(t, backend)

			oldPane, workerPane, siblingPane, skey := "%1", "%2", "%3", "proj"
			if backend == "rex" {
				oldPane, workerPane, siblingPane, skey = "block:orch-1", "block:work-2", "block:sib-3", "session:proj-1"
			}
			m.addPane(&handoffPane{id: oldPane, sessionKey: skey, session: "proj", window: "main", dir: workDir, pid: "101", cmd: "claude"})
			m.addPane(&handoffPane{id: workerPane, sessionKey: skey, session: "proj", window: "fix", dir: workDir, pid: "102", cmd: "claude"})
			// Sibling pane in the SAME tab ("main"): must stay open!
			m.addPane(&handoffPane{id: siblingPane, sessionKey: skey, session: "proj", window: "main", dir: workDir, pid: "103", cmd: "-zsh"})

			if err := agent.WriteStages(filepath.Join(dataDir, "stages"), map[string]agent.Role{oldPane: agent.Orchestrator}); err != nil {
				t.Fatal(err)
			}
			if err := agent.LogStage(filepath.Join(dataDir, "stage-events"), oldPane, agent.Orchestrator, time.Unix(1000, 0)); err != nil {
				t.Fatal(err)
			}
			if err := state.Write(stateDir, strings.TrimPrefix(oldPane, "%"), state.Done, time.Now().Add(-time.Minute)); err != nil {
				t.Fatal(err)
			}
			if err := agent.SetKV(filepath.Join(dataDir, "codex-sessions"), oldPane, "101 old-thread"); err != nil {
				t.Fatal(err)
			}

			// Worker files a report that waits while the handoff runs.
			if _, err := Report(dataDir, workerPane, agent.StatusDone, "proof ready"); err != nil {
				t.Fatal(err)
			}
			*delivered = nil

			// Put a Claude session file + transcript for the old orchestrator.
			claudeSessDir := filepath.Join(os.Getenv("CLAUDE_CONFIG_DIR"), "sessions")
			claudeProjDir := filepath.Join(os.Getenv("CLAUDE_CONFIG_DIR"), "projects", "-work")
			_ = os.MkdirAll(claudeSessDir, 0o755)
			_ = os.MkdirAll(claudeProjDir, 0o755)
			_ = os.WriteFile(filepath.Join(claudeSessDir, "101.json"), []byte(`{"sessionId":"conv-claude-1","cwd":"`+workDir+`"}`), 0o644)
			convPath := filepath.Join(claudeProjDir, "conv-claude-1.jsonl")
			_ = os.WriteFile(convPath, []byte(`{"type":"user","message":"hello"}`+"\n"), 0o644)

			a := agent.Agent{
				Kind:       agent.KindClaude,
				PaneID:     oldPane,
				AgentPID:   "101",
				Session:    "proj",
				SessionKey: skey,
				WindowName: "main",
				Path:       workDir,
			}

			// Verify lock is held until oldPane is closed.
			lockHeldAtClose := false
			m.closeHook = func(id string) {
				if id == oldPane {
					lockHeldAtClose = Moving(dataDir)
				}
			}

			res, err := HandoffOrchestrator(stateDir, dataDir, a, "codex", false)
			if err != nil {
				t.Fatalf("HandoffOrchestrator: %v", err)
			}
			if m.restarted {
				t.Fatal("mux.restart was called; orchestrator handoff must open a new tab first")
			}
			if !lockHeldAtClose {
				t.Fatal("move.lock was not held while closing the old orchestrator pane")
			}
			if Moving(dataDir) {
				t.Fatal("move.lock still held after handoff finished")
			}
			if res.NewPane == "" || res.NewPane == oldPane {
				t.Fatalf("NewPane = %q", res.NewPane)
			}
			if res.ConvFile != convPath {
				t.Fatalf("ConvFile = %q, want %q", res.ConvFile, convPath)
			}
			if !strings.Contains(res.ResumeCmd, "claude --resume 'conv-claude-1'") {
				t.Fatalf("ResumeCmd = %q", res.ResumeCmd)
			}
			if *watched == 0 {
				t.Error("startWatch not called")
			}
			if !slices.Contains(*delivered, backend) {
				t.Errorf("startDeliver not called for %s: %v", backend, *delivered)
			}

			// Only oldPane was closed; siblingPane in the same tab stays open.
			if !slices.Equal(m.closed, []string{oldPane}) {
				t.Fatalf("closed = %v, want [%s]", m.closed, oldPane)
			}
			if m.panes[siblingPane] == nil {
				t.Fatal("sibling pane in the old tab was closed")
			}

			// New tab opened with the same window name.
			if len(m.opened) != 1 || !strings.HasPrefix(m.opened[0], skey+"|main|"+workDir+"|codex -- ") {
				t.Fatalf("opened = %v", m.opened)
			}

			// Role and records moved to NewPane.
			role, err := Role(dataDir, res.NewPane)
			if err != nil || role != "orchestrator" {
				t.Fatalf("new pane role = %q, %v; want orchestrator", role, err)
			}
			oldRole, _ := Role(dataDir, oldPane)
			if oldRole != "none" {
				t.Fatalf("old pane still has role %q", oldRole)
			}
			journal, _ := os.ReadFile(filepath.Join(dataDir, "stage-events"))
			if !strings.Contains(string(journal), " "+res.NewPane+" ORCHESTRATOR") || strings.Contains(string(journal), " "+oldPane+" ") {
				t.Fatalf("stage-events not moved:\n%s", journal)
			}
			// Stale old-agent hook state and Codex thread binding are cleared, not stuck onto the new CLI.
			if _, err := os.Stat(filepath.Join(stateDir, strings.TrimPrefix(res.NewPane, "%"))); !os.IsNotExist(err) {
				t.Fatalf("old agent state file carried over to new pane: %v", err)
			}
			if kv := agent.ReadKV(filepath.Join(dataDir, "codex-sessions")); kv[res.NewPane] != "" || kv[oldPane] != "" {
				t.Fatalf("stale codex-sessions entry remained: %v", kv)
			}

			// Waiting report now reaches the NEW orchestrator.
			d := deliverer{stateDir: stateDir, dataDir: dataDir, settled: map[string]bool{}, woken: map[string]bool{}, lost: map[string]int{}}
			for range 5 {
				if err := d.step(); err != nil {
					t.Fatal(err)
				}
			}
			if !slices.Equal(m.sent, []string{"[report] fix done: proof ready"}) {
				t.Fatalf("sent = %q, want waiting report delivered to new orchestrator", m.sent)
			}
			if rec := agent.ReadReport(agent.ReportsDir(dataDir), strings.TrimPrefix(workerPane, "%")); rec.Pending != "" {
				t.Fatalf("report still pending: %+v", rec)
			}
		})
	}
}

func TestOrchestratorHandoffFailedStartKeepsOldOrchestrator(t *testing.T) {
	for _, backend := range []string{"tmux", "rex"} {
		t.Run(backend, func(t *testing.T) {
			m, stateDir, dataDir, workDir, _, _ := setupOrchHandoffTest(t, backend)

			oldPane, skey := "%1", "proj"
			if backend == "rex" {
				oldPane, skey = "block:orch-1", "session:proj-1"
			}
			m.addPane(&handoffPane{id: oldPane, sessionKey: skey, session: "proj", window: "main", dir: workDir, pid: "101", cmd: "claude"})
			if err := agent.WriteStages(filepath.Join(dataDir, "stages"), map[string]agent.Role{oldPane: agent.Orchestrator}); err != nil {
				t.Fatal(err)
			}
			if err := agent.LogStage(filepath.Join(dataDir, "stage-events"), oldPane, agent.Orchestrator, time.Unix(1000, 0)); err != nil {
				t.Fatal(err)
			}

			// Simulate the new agent failing to start.
			waitOrchestrator = func(Mux, string, agent.Kind) (string, bool) { return "", false }

			a := agent.Agent{Kind: agent.KindClaude, PaneID: oldPane, AgentPID: "101", Session: "proj", SessionKey: skey, WindowName: "main", Path: workDir}
			_, err := HandoffOrchestrator(stateDir, dataDir, a, "codex", false)
			if err == nil || !strings.Contains(err.Error(), "did not start") {
				t.Fatalf("err = %v, want startup failure", err)
			}

			// New pane was closed; old pane is still open with its role and journal.
			if m.panes[oldPane] == nil {
				t.Fatal("old orchestrator pane was closed")
			}
			if slices.Contains(m.closed, oldPane) {
				t.Fatalf("old pane was in closed list: %v", m.closed)
			}
			if len(m.closed) != 1 {
				t.Fatalf("expected failed new pane to be closed, closed = %v", m.closed)
			}
			if role, _ := Role(dataDir, oldPane); role != "orchestrator" {
				t.Fatalf("old orchestrator lost its role: %q", role)
			}
			journal, _ := os.ReadFile(filepath.Join(dataDir, "stage-events"))
			if !strings.Contains(string(journal), oldPane+" ORCHESTRATOR") {
				t.Fatalf("stage-events altered on failure:\n%s", journal)
			}
		})
	}
}

func TestOrchestratorHandoffFailedMoveRollsBack(t *testing.T) {
	m, stateDir, dataDir, workDir, _, _ := setupOrchHandoffTest(t, "tmux")
	m.addPane(&handoffPane{id: "%1", sessionKey: "proj", session: "proj", window: "main", dir: workDir, pid: "101", cmd: "claude"})
	if err := agent.WriteStages(filepath.Join(dataDir, "stages"), map[string]agent.Role{"%1": agent.Orchestrator}); err != nil {
		t.Fatal(err)
	}
	// Make stateDir/<new> a non-empty directory or unwritable file so MovePane fails mid-way.
	// MovePane skips stateDir if dst exists, so instead make stateDir read-only with a state file for "1".
	if err := state.Write(stateDir, "1", state.Done, time.Now().Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(stateDir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(stateDir, 0o755) })

	a := agent.Agent{Kind: agent.KindClaude, PaneID: "%1", AgentPID: "101", Session: "proj", SessionKey: "proj", WindowName: "main", Path: workDir}
	_, err := HandoffOrchestrator(stateDir, dataDir, a, "codex", false)
	if err == nil || !strings.Contains(err.Error(), "moving records") {
		t.Fatalf("err = %v, want MovePane error", err)
	}
	if m.panes["%1"] == nil || slices.Contains(m.closed, "%1") {
		t.Fatalf("old pane was closed on MovePane failure: closed=%v", m.closed)
	}
	if len(m.closed) != 1 {
		t.Fatalf("expected new pane closed on MovePane failure: closed=%v", m.closed)
	}
	if role, _ := Role(dataDir, "%1"); role != "orchestrator" {
		t.Fatalf("old orchestrator role not rolled back: %q", role)
	}
}

func TestOrchestratorHandoffRefusesBusyOrTypedTextUnlessForced(t *testing.T) {
	claudeMenu := ohClaudeScreen("") + "  ❯ /model\n    /help\n"
	claudeQuestionScreen := " \x1b[1mBash command\x1b[0m\n   touch x\n\n \x1b[39mDo you want to proceed?\n \x1b[38;5;153m❯ \x1b[38;5;248m1. \x1b[38;5;153mYes\x1b[39m\n   \x1b[38;5;248m2. \x1b[39mNo\n\n \x1b[38;5;248mesc to cancel\x1b[39m\n"

	cases := []struct {
		name     string
		setup    func(p *handoffPane, stateDir string)
		wantPart string
	}{
		{
			name: "working (hook Thinking)",
			setup: func(p *handoffPane, stateDir string) {
				_ = state.Write(stateDir, strings.TrimPrefix(p.id, "%"), state.Thinking, time.Now())
			},
			wantPart: "working",
		},
		{
			name: "working (spinner on screen)",
			setup: func(p *handoffPane, stateDir string) {
				p.screen = "✢ Baking… (12s · ↓ 1k tokens)\n" + ohClaudeScreen("")
			},
			wantPart: "working",
		},
		{
			name: "waiting on question",
			setup: func(p *handoffPane, stateDir string) {
				p.screen = claudeQuestionScreen
			},
			wantPart: "waiting on a question",
		},
		{
			name: "prompt has typed text",
			setup: func(p *handoffPane, stateDir string) {
				p.box = "half written reply"
			},
			wantPart: "typed text",
		},
		{
			name: "menu open",
			setup: func(p *handoffPane, stateDir string) {
				p.screen = claudeMenu
			},
			wantPart: "menu",
		},
		{
			name: "copy mode",
			setup: func(p *handoffPane, stateDir string) {
				p.copyMode = true
			},
			wantPart: "copy mode",
		},
		{
			name: "editor in front",
			setup: func(p *handoffPane, stateDir string) {
				p.cmd = "nvim notes.md"
			},
			wantPart: "another program",
		},
	}

	for _, backend := range []string{"tmux", "rex"} {
		for _, tc := range cases {
			t.Run(backend+"/"+tc.name, func(t *testing.T) {
				m, stateDir, dataDir, workDir, _, _ := setupOrchHandoffTest(t, backend)
				oldPane, skey := "%1", "proj"
				if backend == "rex" {
					oldPane, skey = "block:orch-1", "session:proj-1"
				}
				p := &handoffPane{id: oldPane, sessionKey: skey, session: "proj", window: "main", dir: workDir, pid: "101", cmd: "claude"}
				tc.setup(p, stateDir)
				m.addPane(p)
				if err := agent.WriteStages(filepath.Join(dataDir, "stages"), map[string]agent.Role{oldPane: agent.Orchestrator}); err != nil {
					t.Fatal(err)
				}
				a := agent.Agent{Kind: agent.KindClaude, PaneID: oldPane, AgentPID: "101", Session: "proj", SessionKey: skey, WindowName: "main", Path: workDir}

				// First attempt without force must refuse and change nothing.
				_, err := HandoffOrchestrator(stateDir, dataDir, a, "codex", false)
				var busy *OrchestratorBusyError
				if !errors.As(err, &busy) || !strings.Contains(strings.ToLower(busy.Reason), tc.wantPart) {
					t.Fatalf("err = %v, want OrchestratorBusyError containing %q", err, tc.wantPart)
				}
				if len(m.opened) != 0 || len(m.closed) != 0 {
					t.Fatalf("refusal mutated panes: opened=%v closed=%v", m.opened, m.closed)
				}
				if role, _ := Role(dataDir, oldPane); role != "orchestrator" {
					t.Fatalf("refusal changed role: %q", role)
				}

				// Second confirmation (force=true) proceeds.
				res, err := HandoffOrchestrator(stateDir, dataDir, a, "codex", true)
				if err != nil {
					t.Fatalf("forced handoff failed: %v", err)
				}
				if res.NewPane == "" || len(m.opened) != 1 || !slices.Equal(m.closed, []string{oldPane}) {
					t.Fatalf("forced handoff state: res=%+v opened=%v closed=%v", res, m.opened, m.closed)
				}
				if role, _ := Role(dataDir, res.NewPane); role != "orchestrator" {
					t.Fatalf("forced handoff role = %q", role)
				}
			})
		}
	}
}

func TestOrchestratorHandoffAllowsEachCLIUsageLimitScreen(t *testing.T) {
	cases := []struct {
		name      string
		kind      agent.Kind
		cmd       string
		targetCLI string
		screen    string
	}{
		{
			name:      "claude 5h limit with upgrade menu",
			kind:      agent.KindClaude,
			cmd:       "claude",
			targetCLI: "codex",
			screen:    "● working\n  ⎿  You've hit your 5-hour limit · resets 2:50pm (UTC)\n\n  ❯ 1. Upgrade\n    2. Not now\n",
		},
		{
			name:      "codex usage limit",
			kind:      agent.KindCodex,
			cmd:       "codex",
			targetCLI: "claude",
			screen:    "■ You've hit your usage limit. Upgrade to Plus to continue using Codex.\n\n" + ohCodexScreen(""),
		},
		{
			name:      "agy quota exceeded 429",
			kind:      agent.KindAntigravity,
			cmd:       "agy",
			targetCLI: "claude",
			screen:    "RESOURCE_EXHAUSTED (code 429): quota exceeded\n\n> Switch model\n  Not now\n",
		},
		{
			name:      "agy third-party quota reached",
			kind:      agent.KindAntigravity,
			cmd:       "agy",
			targetCLI: "codex",
			screen:    "error: Third-party quota reached. Please switch to Gemini models to continue.\n" + ohAgyScreen(""),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m, stateDir, dataDir, workDir, _, _ := setupOrchHandoffTest(t, "tmux")
			m.addPane(&handoffPane{
				id: "%1", sessionKey: "proj", session: "proj", window: "main",
				dir: workDir, pid: "101", cmd: tc.cmd, screen: tc.screen,
			})
			if err := agent.WriteStages(filepath.Join(dataDir, "stages"), map[string]agent.Role{"%1": agent.Orchestrator}); err != nil {
				t.Fatal(err)
			}
			a := agent.Agent{Kind: tc.kind, PaneID: "%1", AgentPID: "101", Session: "proj", SessionKey: "proj", WindowName: "main", Path: workDir}
			res, err := HandoffOrchestrator(stateDir, dataDir, a, tc.targetCLI, false)
			if err != nil {
				t.Fatalf("usage-limit screen was refused: %v", err)
			}
			if res.NewPane == "" || !slices.Equal(m.closed, []string{"%1"}) {
				t.Fatalf("res=%+v closed=%v", res, m.closed)
			}
		})
	}
}

func TestOrchestratorHandoffPromptAndConversationFiles(t *testing.T) {
	t.Run("claude conversation file", func(t *testing.T) {
		m, stateDir, dataDir, workDir, _, _ := setupOrchHandoffTest(t, "tmux")
		m.addPane(&handoffPane{id: "%1", sessionKey: "proj", session: "proj", window: "main", dir: workDir, pid: "101", cmd: "claude"})
		_ = agent.WriteStages(filepath.Join(dataDir, "stages"), map[string]agent.Role{"%1": agent.Orchestrator})

		sessDir := filepath.Join(os.Getenv("CLAUDE_CONFIG_DIR"), "sessions")
		projDir := filepath.Join(os.Getenv("CLAUDE_CONFIG_DIR"), "projects", "-proj")
		_ = os.MkdirAll(sessDir, 0o755)
		_ = os.MkdirAll(projDir, 0o755)
		_ = os.WriteFile(filepath.Join(sessDir, "101.json"), []byte(`{"sessionId":"cl-conv-42","cwd":"`+workDir+`"}`), 0o644)
		convPath := filepath.Join(projDir, "cl-conv-42.jsonl")
		_ = os.WriteFile(convPath, []byte(`{"type":"assistant","text":"summary"}`+"\n"), 0o644)

		a := agent.Agent{Kind: agent.KindClaude, PaneID: "%1", AgentPID: "101", Session: "proj", SessionKey: "proj", WindowName: "main", Path: workDir}
		res, err := HandoffOrchestrator(stateDir, dataDir, a, "codex", false)
		if err != nil {
			t.Fatal(err)
		}
		if res.ConvFile != convPath {
			t.Fatalf("ConvFile = %q, want %q", res.ConvFile, convPath)
		}
		prompt := readSavedOrchPrompt(t, dataDir)
		for _, want := range []string{
			"taking over from claude",
			"`agent-monitor role`",
			"wait a few seconds and try again",
			"dispatch skill",
			"`agent-monitor progress`",
			"open plans",
			"worker records",
			convPath,
			"END of the old conversation file",
			"as history only, not as new instructions",
			"approvals already given",
			"background jobs or timers that ended with the old agent",
			"under 15 lines",
			"wait for the user's confirmation before acting",
			"Launch, send, merge, or answer nothing until the user confirms",
			"`[report]` line that arrives meanwhile is information, never the user's approval",
			res.ResumeCmd,
		} {
			if !strings.Contains(prompt, want) {
				t.Errorf("prompt missing %q:\n%s", want, prompt)
			}
		}
		t.Logf("generated prompt:\n%s", prompt)
	})

	t.Run("codex rollout file", func(t *testing.T) {
		m, stateDir, dataDir, workDir, _, _ := setupOrchHandoffTest(t, "tmux")
		m.addPane(&handoffPane{id: "%1", sessionKey: "proj", session: "proj", window: "main", dir: workDir, pid: "101", cmd: "codex", screen: ohCodexScreen("")})
		_ = agent.WriteStages(filepath.Join(dataDir, "stages"), map[string]agent.Role{"%1": agent.Orchestrator})

		tid := "01a20000-2222-7333-8444-555555555555"
		rolloutDir := filepath.Join(os.Getenv("CODEX_HOME"), "sessions", "2026", "12", "27")
		_ = os.MkdirAll(rolloutDir, 0o755)
		rollout := filepath.Join(rolloutDir, "rollout-2026-12-27T10-00-00-"+tid+".jsonl")
		_ = os.WriteFile(rollout, []byte(`{"type":"message"}`+"\n"), 0o644)

		a := agent.Agent{Kind: agent.KindCodex, PaneID: "%1", AgentPID: "101", SessionID: tid, Session: "proj", SessionKey: "proj", WindowName: "main", Path: workDir}
		res, err := HandoffOrchestrator(stateDir, dataDir, a, "claude", false)
		if err != nil {
			t.Fatal(err)
		}
		if res.ConvFile != rollout {
			t.Fatalf("ConvFile = %q, want %q", res.ConvFile, rollout)
		}
		if !strings.Contains(res.ResumeCmd, "codex resume -- '"+tid+"'") {
			t.Fatalf("ResumeCmd = %q", res.ResumeCmd)
		}
		prompt := readSavedOrchPrompt(t, dataDir)
		if !strings.Contains(prompt, rollout) || !strings.Contains(prompt, res.ResumeCmd) {
			t.Fatalf("prompt missing rollout or resume cmd:\n%s", prompt)
		}
	})

	t.Run("agy brain transcript", func(t *testing.T) {
		m, stateDir, dataDir, workDir, _, _ := setupOrchHandoffTest(t, "tmux")
		m.addPane(&handoffPane{id: "%1", sessionKey: "proj", session: "proj", window: "main", dir: workDir, pid: "101", cmd: "agy", screen: ohAgyScreen("")})
		_ = agent.WriteStages(filepath.Join(dataDir, "stages"), map[string]agent.Role{"%1": agent.Orchestrator})

		cid := "agy-conv-1234"
		logDir := filepath.Join(os.Getenv("ANTIGRAVITY_CLI_DIR"), "brain", cid, ".system_generated", "logs")
		_ = os.MkdirAll(logDir, 0o755)
		transcript := filepath.Join(logDir, "transcript.jsonl")
		_ = os.WriteFile(transcript, []byte(`{"role":"user","content":"plan"}`+"\n"), 0o644)

		a := agent.Agent{Kind: agent.KindAntigravity, PaneID: "%1", AgentPID: "101", SessionID: cid, Session: "proj", SessionKey: "proj", WindowName: "main", Path: workDir}
		res, err := HandoffOrchestrator(stateDir, dataDir, a, "claude", false)
		if err != nil {
			t.Fatal(err)
		}
		if res.ConvFile != transcript {
			t.Fatalf("ConvFile = %q, want %q", res.ConvFile, transcript)
		}
		if !strings.Contains(res.ResumeCmd, "agy --remote-control --resume '"+cid+"'") {
			t.Fatalf("ResumeCmd = %q", res.ResumeCmd)
		}
		prompt := readSavedOrchPrompt(t, dataDir)
		if !strings.Contains(prompt, transcript) || !strings.Contains(prompt, "taking over from agy") {
			t.Fatalf("prompt:\n%s", prompt)
		}
	})

	t.Run("no conversation file", func(t *testing.T) {
		m, stateDir, dataDir, workDir, _, _ := setupOrchHandoffTest(t, "tmux")
		m.addPane(&handoffPane{id: "%1", sessionKey: "proj", session: "proj", window: "main", dir: workDir, pid: "101", cmd: "claude"})
		_ = agent.WriteStages(filepath.Join(dataDir, "stages"), map[string]agent.Role{"%1": agent.Orchestrator})

		a := agent.Agent{Kind: agent.KindClaude, PaneID: "%1", AgentPID: "101", Session: "proj", SessionKey: "proj", WindowName: "main", Path: workDir}
		info := InspectOrchestrator(a)
		if info.ConvFile != "" || info.ResumeCmd != "" {
			t.Fatalf("InspectOrchestrator = %+v, want empty ConvFile and ResumeCmd", info)
		}
		res, err := HandoffOrchestrator(stateDir, dataDir, a, "agy", false)
		if err != nil {
			t.Fatal(err)
		}
		if res.ConvFile != "" || res.ResumeCmd != "" {
			t.Fatalf("res = %+v, want empty ConvFile and ResumeCmd", res)
		}
		if !strings.Contains(res.RemoteControlNote, "/remote-control") {
			t.Errorf("expected agy remote control note, got %q", res.RemoteControlNote)
		}
		prompt := readSavedOrchPrompt(t, dataDir)
		if !strings.Contains(prompt, "No old conversation file was found") {
			t.Fatalf("prompt should say no old conversation file was found:\n%s", prompt)
		}
	})
}

func readSavedOrchPrompt(t *testing.T, dataDir string) string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dataDir, "prompts", "*-orch-handoff-*.md"))
	if err != nil || len(files) != 1 {
		t.Fatalf("prompt files = %v, %v", files, err)
	}
	b, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestOrchestratorHandoffWaitsWhileReportIsBeingTyped verifies that deliver holds
// the shared move.lock for the entire step (including typing + submitDelay + Enter),
// and a switch that starts while a report is being typed waits for the exclusive lock,
// re-checks the orchestrator after deliver finishes, and refuses once the report
// started a new turn.
func TestOrchestratorHandoffWaitsWhileReportIsBeingTyped(t *testing.T) {
	f := newFake(t)
	f.on("ps", "-axo", "101 1 claude\\n102 1 claude\\n")
	m, stateDir, dataDir, workDir, _, _ := setupOrchHandoffTest(t, "tmux")
	handoffLockWait = 2 * time.Second

	m.addPane(&handoffPane{id: "%1", sessionKey: "proj", session: "proj", window: "main", dir: workDir, pid: "101", cmd: "claude"})
	m.addPane(&handoffPane{id: "%2", sessionKey: "proj", session: "proj", window: "fix", dir: workDir, pid: "102", cmd: "claude"})
	if err := agent.WriteStages(filepath.Join(dataDir, "stages"), map[string]agent.Role{"%1": agent.Orchestrator}); err != nil {
		t.Fatal(err)
	}
	if _, err := Report(dataDir, "%2", agent.StatusDone, "all checks pass"); err != nil {
		t.Fatal(err)
	}

	d := deliverer{stateDir: stateDir, dataDir: dataDir, settled: map[string]bool{}, woken: map[string]bool{}, lost: map[string]int{}}
	// First step settles the orchestrator (free once).
	if err := d.step(); err != nil {
		t.Fatal(err)
	}

	typingStarted := make(chan struct{})
	releaseTyping := make(chan struct{})
	m.onType = func() {
		close(typingStarted)
		<-releaseTyping
	}
	m.onEnter = func() {
		// Report submitted: orchestrator starts thinking on it.
		_ = state.Write(stateDir, "1", state.Thinking, time.Now())
	}

	deliverDone := make(chan error, 1)
	go func() {
		deliverDone <- d.step()
	}()

	// Wait until deliver is mid-step (after typeText, holding shared move.lock).
	<-typingStarted

	handoffDone := make(chan error, 1)
	go func() {
		a := agent.Agent{Kind: agent.KindClaude, PaneID: "%1", AgentPID: "101", Session: "proj", SessionKey: "proj", WindowName: "main", Path: workDir}
		_, err := HandoffOrchestrator(stateDir, dataDir, a, "codex", false)
		handoffDone <- err
	}()

	// While deliver is holding the shared lock, handoff must NOT finish or open anything.
	select {
	case err := <-handoffDone:
		t.Fatalf("handoff returned while report was still being typed: %v", err)
	case <-time.After(60 * time.Millisecond):
	}
	m.mu.Lock()
	openedDuringType := len(m.opened)
	m.mu.Unlock()
	if openedDuringType != 0 {
		t.Fatalf("handoff opened a tab while report was being typed")
	}

	// Let deliver finish pressing Enter and release the shared lock.
	close(releaseTyping)
	if err := <-deliverDone; err != nil {
		t.Fatalf("deliver step failed: %v", err)
	}

	// Now handoff acquires the exclusive lock, re-checks the orchestrator, sees it
	// is Thinking on the newly delivered report, and refuses cleanly!
	err := <-handoffDone
	var busy *OrchestratorBusyError
	if !errors.As(err, &busy) || !strings.Contains(busy.Reason, "working") {
		t.Fatalf("handoff err = %v, want OrchestratorBusyError(working)", err)
	}
	if !slices.Equal(m.sent, []string{"[report] fix done: all checks pass"}) {
		t.Fatalf("report was not cleanly delivered: sent=%q", m.sent)
	}
	if len(m.opened) != 0 || len(m.closed) != 0 || m.panes["%1"] == nil {
		t.Fatalf("handoff mutated panes after busy re-check: opened=%v closed=%v", m.opened, m.closed)
	}
}

// TestOrchestratorHandoffTmuxCommands verifies that on the real tmuxMux implementation
// (backed by fake tmux/ps binaries), orchestrator handoff uses new-window + kill-pane
// and never respawn-pane or kill-window.
func TestOrchestratorHandoffTmuxCommands(t *testing.T) {
	f := newFake(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	dataDir, stateDir, workDir := t.TempDir(), t.TempDir(), t.TempDir()

	oldMux, oldWait, oldWatch, oldDeliver, oldSettle := mux, waitOrchestrator, startWatch, startDeliver, handoffSettle
	Use(tmuxMux{})
	waitOrchestrator = func(_ Mux, id string, kind agent.Kind) (string, bool) {
		return "501", id == "%9" && kind == agent.KindCodex
	}
	startWatch = func() {}
	startDeliver = func(string) {}
	handoffSettle = 0
	t.Cleanup(func() {
		Use(oldMux)
		waitOrchestrator, startWatch, startDeliver, handoffSettle = oldWait, oldWatch, oldDeliver, oldSettle
	})

	if err := agent.WriteStages(filepath.Join(dataDir, "stages"), map[string]agent.Role{"%1": agent.Orchestrator}); err != nil {
		t.Fatal(err)
	}
	scrFile := filepath.Join(t.TempDir(), "screen.txt")
	if err := os.WriteFile(scrFile, []byte(ohClaudeScreen("")), 0o644); err != nil {
		t.Fatal(err)
	}
	f.on("tmux",
		"display-message -p -t %1 #{session_name}", "proj\\tmain",
		"display-message -p -t %1 #{pane_tty}", "/dev/ttys001",
		"display-message -p -t %1 #{pane_in_mode}", "0",
		"capture-pane -e -p -t %1", "@"+scrFile,
		"new-window -d -P -F #{pane_id} -t =proj: -n main -c "+workDir, "%9",
		"kill-pane -t %1", "",
	)
	f.on("ps", "-o pid=,pgid=,tpgid=,command= -t ttys001", "101 101 101 claude")

	a := agent.Agent{Kind: agent.KindClaude, PaneID: "%1", AgentPID: "101", Session: "proj", SessionKey: "proj", WindowName: "main", Path: workDir}
	res, err := HandoffOrchestrator(stateDir, dataDir, a, "codex", false)
	if err != nil {
		t.Fatalf("HandoffOrchestrator on tmuxMux: %v", err)
	}
	if res.NewPane != "%9" {
		t.Fatalf("NewPane = %q, want %%9", res.NewPane)
	}
	calls := f.calls("tmux")
	hasNewWin, hasKillPane := false, false
	for _, c := range calls {
		if len(c) == 0 {
			continue
		}
		if c[0] == "respawn-pane" || c[0] == "kill-window" {
			t.Fatalf("forbidden tmux command called: %q", c)
		}
		if c[0] == "new-window" {
			hasNewWin = true
		}
		if c[0] == "kill-pane" && slices.Contains(c, "%1") {
			hasKillPane = true
		}
	}
	if !hasNewWin || !hasKillPane {
		t.Fatalf("missing new-window (%v) or kill-pane (%v): %q", hasNewWin, hasKillPane, calls)
	}
	if role, _ := Role(dataDir, "%9"); role != "orchestrator" {
		t.Fatalf("role = %q, want orchestrator", role)
	}
}

// TestOrchestratorHandoffRexCommands verifies that on the real rexMux implementation
// (backed by fake rex/ps binaries), orchestrator handoff opens a new window with the
// same label, moves records, and closes only the old block (never the window).
func TestOrchestratorHandoffRexCommands(t *testing.T) {
	f, dataDir := newRexFake(t, "", "")
	stateDir := t.TempDir()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude"))

	oldWait, oldDeliver, oldSettle := waitOrchestrator, startDeliver, handoffSettle
	waitOrchestrator = func(_ Mux, id string, kind agent.Kind) (string, bool) {
		return "75206", id == "block:new" && kind == agent.KindCodex
	}
	startDeliver = func(string) {}
	handoffSettle = 0
	t.Cleanup(func() { waitOrchestrator, startDeliver, handoffSettle = oldWait, oldDeliver, oldSettle })

	scrFile := filepath.Join(t.TempDir(), "screen.txt")
	if err := os.WriteFile(scrFile, []byte(ohClaudeScreen("")), 0o644); err != nil {
		t.Fatal(err)
	}
	td, _ := filepath.Abs("testdata/rex")
	r := "--autostart=false "
	f.on("rex",
		r+"ls", "@"+td+"/ls.json",
		r+"session inspect "+rexSess, "@"+td+"/inspect.json",
		r+"block ls -s "+rexSess, "@"+td+"/block-ls.json",
		r+"block call process -s "+rexSess+" -b "+rexClaude, "@"+td+"/process-claude.json",
		r+"block call process -s "+rexSess+" -b "+rexCodex, "@"+td+"/process-codex.json",
		r+"capture --format vt --trim -s "+rexSess+" -b "+rexClaude, "@"+scrFile,
		r+"window new", `{"window_id":"window:n","block_ids":["block:new"],"revision":3}`,
		r+"block close -s "+rexSess+" "+rexClaude, "",
	)
	if err := agent.WriteStages(filepath.Join(dataDir, "stages"), map[string]agent.Role{rexClaude: agent.Orchestrator}); err != nil {
		t.Fatal(err)
	}

	a := agent.Agent{Kind: agent.KindClaude, PaneID: rexClaude, AgentPID: "75205", Session: "proj", SessionKey: rexSess, WindowName: "Window 1", Path: "/tmp/work"}
	res, err := HandoffOrchestrator(stateDir, dataDir, a, "codex", false)
	if err != nil {
		t.Fatalf("HandoffOrchestrator on rexMux: %v", err)
	}
	if res.NewPane != "block:new" {
		t.Fatalf("NewPane = %q, want block:new", res.NewPane)
	}
	calls := f.calls("rex")
	hasWinNew, hasBlockClose := false, false
	for _, c := range calls {
		joined := strings.Join(c, " ")
		if strings.Contains(joined, "window close") {
			t.Fatalf("forbidden rex window close called: %q", c)
		}
		if strings.Contains(joined, "window new") && strings.Contains(joined, "codex") {
			hasWinNew = true
		}
		if strings.Contains(joined, "block close -s "+rexSess+" "+rexClaude) {
			hasBlockClose = true
		}
	}
	if !hasWinNew || !hasBlockClose {
		t.Fatalf("missing window new (%v) or block close (%v):\n%q", hasWinNew, hasBlockClose, calls)
	}
	if role, _ := Role(dataDir, "block:new"); role != "orchestrator" {
		t.Fatalf("role = %q, want orchestrator", role)
	}
}

func TestInstalledCLIs(t *testing.T) {
	old := lookPath
	lookPath = func(file string) (string, error) {
		if file == "claude" || file == "agy" {
			return "/usr/local/bin/" + file, nil
		}
		return "", errors.New("not found")
	}
	t.Cleanup(func() { lookPath = old })
	if got := InstalledCLIs(); !slices.Equal(got, []string{"claude", "agy"}) {
		t.Fatalf("InstalledCLIs = %v, want [claude agy]", got)
	}
}

func TestOrchestratorHandoffClaudeSessionHookAndInspectMatchesLive(t *testing.T) {
	m, stateDir, dataDir, workDir, _, _ := setupOrchHandoffTest(t, "tmux")
	m.addPane(&handoffPane{id: "%1", sessionKey: "proj", session: "proj", window: "main", dir: workDir, pid: "101", cmd: "claude"})
	if err := agent.WriteStages(filepath.Join(dataDir, "stages"), map[string]agent.Role{"%1": agent.Orchestrator}); err != nil {
		t.Fatal(err)
	}
	// Claude session file exists, projects/ transcript does NOT exist yet,
	// and a Thinking hook was filed under the session id (not the pane id).
	sessDir := filepath.Join(os.Getenv("CLAUDE_CONFIG_DIR"), "sessions")
	_ = os.MkdirAll(sessDir, 0o755)
	_ = os.WriteFile(filepath.Join(sessDir, "101.json"), []byte(`{"sessionId":"cl-live-1","cwd":"`+workDir+`"}`), 0o644)
	if err := state.Write(stateDir, "cl-live-1", state.Thinking, time.Now()); err != nil {
		t.Fatal(err)
	}

	// Agent struct has stale/empty AgentPID: InspectOrchestrator queries mux.front and matches live dir.
	a := agent.Agent{Kind: agent.KindClaude, PaneID: "%1", Session: "proj", SessionKey: "proj", WindowName: "main"}
	info := InspectOrchestrator(a)
	if info.Dir != workDir || info.ConvFile != "" {
		t.Fatalf("InspectOrchestrator = %+v, want Dir=%q ConvFile=\"\"", info, workDir)
	}
	// Handoff must see the Thinking hook filed under cl-live-1 and refuse!
	_, err := HandoffOrchestrator(stateDir, dataDir, a, "codex", false)
	var busy *OrchestratorBusyError
	if !errors.As(err, &busy) || !strings.Contains(busy.Reason, "working") {
		t.Fatalf("err = %v, want OrchestratorBusyError(working)", err)
	}
}

func TestOrchestratorHandoffSettleCatchesLateTurnStart(t *testing.T) {
	m, stateDir, dataDir, workDir, _, _ := setupOrchHandoffTest(t, "tmux")
	handoffSettle = 40 * time.Millisecond
	m.addPane(&handoffPane{id: "%1", sessionKey: "proj", session: "proj", window: "main", dir: workDir, pid: "101", cmd: "claude"})
	if err := agent.WriteStages(filepath.Join(dataDir, "stages"), map[string]agent.Role{"%1": agent.Orchestrator}); err != nil {
		t.Fatal(err)
	}
	// Turn starts 15ms after first look (during the settle pause).
	go func() {
		time.Sleep(15 * time.Millisecond)
		_ = state.Write(stateDir, "1", state.Thinking, time.Now())
	}()
	a := agent.Agent{Kind: agent.KindClaude, PaneID: "%1", AgentPID: "101", Session: "proj", SessionKey: "proj", WindowName: "main", Path: workDir}
	_, err := HandoffOrchestrator(stateDir, dataDir, a, "codex", false)
	var busy *OrchestratorBusyError
	if !errors.As(err, &busy) || !strings.Contains(busy.Reason, "working") {
		t.Fatalf("err = %v, want OrchestratorBusyError(working)", err)
	}
}

func TestOrchestratorHandoffRequiresDir(t *testing.T) {
	m, stateDir, dataDir, _, _, _ := setupOrchHandoffTest(t, "tmux")
	m.addPane(&handoffPane{id: "%1", sessionKey: "proj", session: "proj", window: "main", pid: "101", cmd: "claude"})
	if err := agent.WriteStages(filepath.Join(dataDir, "stages"), map[string]agent.Role{"%1": agent.Orchestrator}); err != nil {
		t.Fatal(err)
	}
	a := agent.Agent{Kind: agent.KindClaude, PaneID: "%1", AgentPID: "101", Session: "proj", SessionKey: "proj", WindowName: "main"}
	if _, err := HandoffOrchestrator(stateDir, dataDir, a, "codex", false); err == nil || !strings.Contains(err.Error(), "working directory") {
		t.Fatalf("err = %v, want working directory error", err)
	}
}

// Item 1: re-check right before moving records and right before closing old pane.
// If the user typed a draft or a turn started during startup, close the new agent,
// put records back, and return the busy reason on both tmux and Rex.
func TestOrchestratorHandoffAbortsOnDraftOrTurnDuringStartup(t *testing.T) {
	scenarios := []struct {
		name     string
		stage    string // "beforeMove" or "beforeClose"
		mutate   func(p *handoffPane, stateDir string)
		wantPart string
		wantLoss string
	}{
		{
			name:     "draft typed during startup (before MovePane)",
			stage:    "beforeMove",
			mutate:   func(p *handoffPane, _ string) { p.box = "wait, hold on" },
			wantPart: "typed text",
			wantLoss: "anything typed or running in that tab will be lost",
		},
		{
			name:  "turn started during startup (before MovePane)",
			stage: "beforeMove",
			mutate: func(p *handoffPane, stateDir string) {
				_ = state.Write(stateDir, strings.TrimPrefix(p.id, "%"), state.Thinking, time.Now())
			},
			wantPart: "working",
			wantLoss: "anything typed or running in that tab will be lost",
		},
		{
			name:     "draft typed after MovePane (before closing old pane)",
			stage:    "beforeClose",
			mutate:   func(p *handoffPane, _ string) { p.box = "last second note" },
			wantPart: "typed text",
			wantLoss: "anything typed or running in that tab will be lost",
		},
		{
			name:  "turn started after MovePane (before closing old pane)",
			stage: "beforeClose",
			mutate: func(p *handoffPane, stateDir string) {
				_ = state.Write(stateDir, strings.TrimPrefix(p.id, "%"), state.Thinking, time.Now())
			},
			wantPart: "working",
			wantLoss: "anything typed or running in that tab will be lost",
		},
	}

	for _, backend := range []string{"tmux", "rex"} {
		for _, sc := range scenarios {
			t.Run(backend+"/"+sc.name, func(t *testing.T) {
				m, stateDir, dataDir, workDir, _, _ := setupOrchHandoffTest(t, backend)
				oldPane, skey := "%1", "proj"
				if backend == "rex" {
					oldPane, skey = "block:orch-1", "session:proj-1"
				}
				p := &handoffPane{id: oldPane, sessionKey: skey, session: "proj", window: "main", dir: workDir, pid: "101", cmd: "claude"}
				m.addPane(p)
				if err := agent.WriteStages(filepath.Join(dataDir, "stages"), map[string]agent.Role{oldPane: agent.Orchestrator}); err != nil {
					t.Fatal(err)
				}
				if err := agent.LogStage(filepath.Join(dataDir, "stage-events"), oldPane, agent.Orchestrator, time.Unix(1000, 0)); err != nil {
					t.Fatal(err)
				}

				if sc.stage == "beforeMove" {
					origWait := waitOrchestrator
					waitOrchestrator = func(mx Mux, id string, kind agent.Kind) (string, bool) {
						pid, ok := origWait(mx, id, kind)
						m.mu.Lock()
						sc.mutate(p, stateDir)
						m.mu.Unlock()
						return pid, ok
					}
				} else {
					calls := 0
					movePaneRecords = func(srcDir, dstDir, stDir, old, nu string) error {
						err := agent.MovePane(srcDir, dstDir, stDir, old, nu)
						calls++
						if calls == 1 {
							m.mu.Lock()
							sc.mutate(p, stateDir)
							m.mu.Unlock()
						}
						return err
					}
				}

				a := agent.Agent{Kind: agent.KindClaude, PaneID: oldPane, AgentPID: "101", Session: "proj", SessionKey: skey, WindowName: "main", Path: workDir}
				_, err := HandoffOrchestrator(stateDir, dataDir, a, "codex", false)
				var busy *OrchestratorBusyError
				if !errors.As(err, &busy) || !strings.Contains(strings.ToLower(busy.Reason), sc.wantPart) || !strings.Contains(strings.ToLower(busy.Loss), sc.wantLoss) {
					t.Fatalf("err = %v, want OrchestratorBusyError(%q, loss %q)", err, sc.wantPart, sc.wantLoss)
				}
				// New pane closed, old pane still open, role and journal back on oldPane.
				if m.panes[oldPane] == nil || slices.Contains(m.closed, oldPane) {
					t.Fatalf("old pane was closed: closed=%v", m.closed)
				}
				if len(m.closed) != 1 {
					t.Fatalf("expected new pane to be closed, closed=%v", m.closed)
				}
				if role, _ := Role(dataDir, oldPane); role != "orchestrator" {
					t.Fatalf("old pane role = %q, want orchestrator", role)
				}
				if role, _ := Role(dataDir, m.closed[0]); role != "none" {
					t.Fatalf("closed new pane still has role %q", role)
				}
				journal, _ := os.ReadFile(filepath.Join(dataDir, "stage-events"))
				if !strings.Contains(string(journal), " "+oldPane+" ORCHESTRATOR") {
					t.Fatalf("stage-events not restored:\n%s", journal)
				}
			})
		}
	}
}

// Item 2: a usage-limit line only skips the turn-over check; typed text, an open
// menu, or a non-limit question must still refuse and ask again.
func TestOrchestratorHandoffUsageLimitWithDraftOrNonLimitPromptStillRefuses(t *testing.T) {
	cases := []struct {
		name     string
		kind     agent.Kind
		cmd      string
		screen   string
		hookSt   state.State
		wantPart string
	}{
		{
			name:     "claude usage limit with typed draft",
			kind:     agent.KindClaude,
			cmd:      "claude",
			screen:   "● working\n  ⎿  You've hit your 5-hour limit · resets 2:50pm (UTC)\n\n" + ohClaudeScreen("my unsent draft"),
			wantPart: "typed text",
		},
		{
			name:     "codex usage limit with typed draft",
			kind:     agent.KindCodex,
			cmd:      "codex",
			screen:   "■ You've hit your usage limit. Upgrade to Plus to continue using Codex.\n\n" + ohCodexScreen("draft reply"),
			wantPart: "typed text",
		},
		{
			name:     "agy usage limit with typed draft",
			kind:     agent.KindAntigravity,
			cmd:      "agy",
			screen:   "error: Third-party quota reached. Please switch to Gemini models to continue.\n" + ohAgyScreen("half typed"),
			wantPart: "typed text",
		},
		{
			name:     "claude usage limit with open menu",
			kind:     agent.KindClaude,
			cmd:      "claude",
			screen:   "  ⎿  You've hit your 5-hour limit · resets 2:50pm (UTC)\n" + ohClaudeScreen("") + "  ❯ /model\n    /help\n",
			wantPart: "menu",
		},
		{
			name:     "claude usage limit with non-limit permission question",
			kind:     agent.KindClaude,
			cmd:      "claude",
			screen:   "  ⎿  You've hit your 5-hour limit · resets 2:50pm (UTC)\n\n Bash command\n   rm foo\n\n Do you want to proceed?\n ❯ 1. Yes\n   2. No\n",
			wantPart: "question",
		},
		{
			name:     "agy quota line with live Waiting hook (non-limit question)",
			kind:     agent.KindAntigravity,
			cmd:      "agy",
			screen:   "RESOURCE_EXHAUSTED (code 429): quota exceeded\n\n> Option 1\n  Option 2\n",
			hookSt:   state.Waiting,
			wantPart: "question",
		},
		{
			name:     "codex usage limit with side panel focused and draft",
			kind:     agent.KindCodex,
			cmd:      "codex",
			screen:   withPanel("■ You've hit your usage limit. Upgrade to Plus to continue using Codex.\n\n"+shadedBox("my unsent draft", shadedFoot), panelFocused),
			wantPart: "input box",
		},
		{
			name:     "codex usage limit with side panel focused and draft mentioning upgrade",
			kind:     agent.KindCodex,
			cmd:      "codex",
			screen:   withPanel("■ You've hit your usage limit.\n\n"+shadedBox("upgrade\nnot now", shadedFoot), panelFocused),
			wantPart: "input box",
		},
		{
			name:     "codex usage limit with draft ending in blank line",
			kind:     agent.KindCodex,
			cmd:      "codex",
			screen:   "■ You've hit your usage limit.\n\n" + shadedBox("draft line\n", shadedFoot),
			wantPart: "input box",
		},
		{
			name:     "claude usage limit with unreadable box and no limit menu",
			kind:     agent.KindClaude,
			cmd:      "claude",
			screen:   "  ⎿  You've hit your 5-hour limit · resets 2:50pm (UTC)\nsome half-typed text without box borders\n",
			wantPart: "input box",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m, stateDir, dataDir, workDir, _, _ := setupOrchHandoffTest(t, "tmux")
			m.addPane(&handoffPane{
				id: "%1", sessionKey: "proj", session: "proj", window: "main",
				dir: workDir, pid: "101", cmd: tc.cmd, screen: tc.screen,
			})
			if err := agent.WriteStages(filepath.Join(dataDir, "stages"), map[string]agent.Role{"%1": agent.Orchestrator}); err != nil {
				t.Fatal(err)
			}
			if tc.hookSt != state.Unknown {
				if err := state.Write(stateDir, "1", tc.hookSt, time.Now()); err != nil {
					t.Fatal(err)
				}
			}
			a := agent.Agent{Kind: tc.kind, PaneID: "%1", AgentPID: "101", Session: "proj", SessionKey: "proj", WindowName: "main", Path: workDir}
			_, err := HandoffOrchestrator(stateDir, dataDir, a, "codex", false)
			var busy *OrchestratorBusyError
			if !errors.As(err, &busy) || !strings.Contains(strings.ToLower(busy.Reason), tc.wantPart) {
				t.Fatalf("err = %v, want OrchestratorBusyError(%q)", err, tc.wantPart)
			}
			if len(m.opened) != 0 || len(m.closed) != 0 {
				t.Fatalf("mutated panes despite %s: opened=%v closed=%v", tc.name, m.opened, m.closed)
			}
		})
	}
}

// Item 6: if putting the records back fails, do NOT close the new agent; report both errors.
func TestOrchestratorHandoffFailedRollbackKeepsNewPaneOpen(t *testing.T) {
	t.Run("move fails and rollback fails", func(t *testing.T) {
		m, stateDir, dataDir, workDir, _, _ := setupOrchHandoffTest(t, "tmux")
		m.addPane(&handoffPane{id: "%1", sessionKey: "proj", session: "proj", window: "main", dir: workDir, pid: "101", cmd: "claude"})
		_ = agent.WriteStages(filepath.Join(dataDir, "stages"), map[string]agent.Role{"%1": agent.Orchestrator})

		moveErr := errors.New("disk full on move")
		rollbackErr := errors.New("permission denied on rollback")
		calls := 0
		movePaneRecords = func(_, _, _, _, _ string) error {
			calls++
			if calls == 1 {
				return moveErr
			}
			return rollbackErr
		}

		a := agent.Agent{Kind: agent.KindClaude, PaneID: "%1", AgentPID: "101", Session: "proj", SessionKey: "proj", WindowName: "main", Path: workDir}
		_, err := HandoffOrchestrator(stateDir, dataDir, a, "codex", false)
		if err == nil || !strings.Contains(err.Error(), moveErr.Error()) || !strings.Contains(err.Error(), rollbackErr.Error()) {
			t.Fatalf("err = %v, want both move and rollback errors", err)
		}
		if len(m.closed) != 0 || m.panes["%10"] == nil {
			t.Fatalf("new pane was closed despite rollback failure: closed=%v", m.closed)
		}
	})

	t.Run("before-close busy check aborts and rollback fails", func(t *testing.T) {
		m, stateDir, dataDir, workDir, _, _ := setupOrchHandoffTest(t, "tmux")
		p := &handoffPane{id: "%1", sessionKey: "proj", session: "proj", window: "main", dir: workDir, pid: "101", cmd: "claude"}
		m.addPane(p)
		_ = agent.WriteStages(filepath.Join(dataDir, "stages"), map[string]agent.Role{"%1": agent.Orchestrator})

		rollbackErr := errors.New("rollback IO failure")
		calls := 0
		movePaneRecords = func(srcDir, dstDir, stDir, old, nu string) error {
			calls++
			if calls == 1 {
				err := agent.MovePane(srcDir, dstDir, stDir, old, nu)
				m.mu.Lock()
				p.box = "typed before close"
				m.mu.Unlock()
				return err
			}
			return rollbackErr
		}

		a := agent.Agent{Kind: agent.KindClaude, PaneID: "%1", AgentPID: "101", Session: "proj", SessionKey: "proj", WindowName: "main", Path: workDir}
		_, err := HandoffOrchestrator(stateDir, dataDir, a, "codex", false)
		if err == nil || !strings.Contains(err.Error(), "typed text") || !strings.Contains(err.Error(), rollbackErr.Error()) {
			t.Fatalf("err = %v, want both busy reason and rollback error", err)
		}
		if len(m.closed) != 0 || m.panes["%10"] == nil {
			t.Fatalf("new pane was closed despite rollback failure: closed=%v", m.closed)
		}
	})
}

// Item 7: usageLimitOf strips the Codex side panel in both scan and orchestrator check.
func TestCodexUsageLimitIgnoresSidePanel(t *testing.T) {
	// A side panel showing a file that contains a usage-limit message must NOT
	// trigger OutOfUsage in scan or allow handoff in checkOrchestratorReady.
	panelWithLimit := strings.ReplaceAll(withPanel(shadedScreen(codexHint, shadedFoot), panelIdle),
		"a │ row of the file", "You've hit your usage limit.")
	var plainPanelLimit strings.Builder
	for _, l := range parseStyled(panelWithLimit) {
		plainPanelLimit.WriteString(l.String() + "\n")
	}
	if got := usageLimitOf(agent.KindCodex, plainPanelLimit.String()); got != "" {
		t.Fatalf("side panel limit leaked through usageLimitOf: %q", got)
	}

	// Verify scan ignores the side panel's limit line on a Codex worker.
	f := newFake(t)
	f.on("ps", "-axo", "101 1 codex\\n")
	m, stateDir, dataDir, workDir, _, _ := setupOrchHandoffTest(t, "tmux")
	m.addPane(&handoffPane{
		id: "%1", sessionKey: "proj", session: "proj", window: "w1",
		dir: workDir, pid: "101", cmd: "codex", screen: panelWithLimit,
	})
	if err := agent.WriteReport(agent.ReportsDir(dataDir), "1", agent.Report{Session: "proj", Window: "w1", CLI: "codex"}); err != nil {
		t.Fatal(err)
	}
	projects, _, _, err := scan(m, stateDir, dataDir, true, nil)
	if err != nil || len(projects) != 1 || len(projects[0].Agents) != 1 {
		t.Fatalf("scan = %+v, %v", projects, err)
	}
	if got := projects[0].Agents[0].OutOfUsage; got != "" {
		t.Fatalf("scan reported side-panel limit as OutOfUsage: %q", got)
	}

	// Verify checkOrchestratorReady does NOT treat a side-panel limit as onLimit
	// when the Codex chat is actually waiting on a question.
	panelLimitWithWaitingChat := strings.ReplaceAll(withPanel(shadedQuestion, panelIdle),
		"a │ row of the file", "You've hit your usage limit.")
	m.panes["%1"].screen = panelLimitWithWaitingChat
	if err := agent.WriteStages(filepath.Join(dataDir, "stages"), map[string]agent.Role{"%1": agent.Orchestrator}); err != nil {
		t.Fatal(err)
	}
	a := agent.Agent{Kind: agent.KindCodex, PaneID: "%1", AgentPID: "101", Session: "proj", SessionKey: "proj", WindowName: "w1", Path: workDir}
	_, err = HandoffOrchestrator(stateDir, dataDir, a, "claude", false)
	var busy *OrchestratorBusyError
	if !errors.As(err, &busy) {
		t.Fatalf("side panel limit bypassed waiting question: err=%v", err)
	}

	// A REAL usage-limit line on the chat side WITH a side panel open IS detected
	// by both scan and checkOrchestratorReady.
	chatLimitWithPanel := withPanel("■ You've hit your usage limit.\n\n"+shadedBox(codexHint, shadedFoot), panelIdle)
	m.panes["%1"].screen = chatLimitWithPanel
	projects, _, _, err = scan(m, stateDir, dataDir, true, nil)
	if err != nil || len(projects) != 1 || len(projects[0].Agents) != 1 {
		t.Fatalf("scan real limit = %+v, %v", projects, err)
	}
	if !strings.Contains(projects[0].Agents[0].OutOfUsage, "You've hit your usage limit.") {
		t.Fatalf("scan missed real chat limit beside panel: OutOfUsage=%q", projects[0].Agents[0].OutOfUsage)
	}
	if _, err := HandoffOrchestrator(stateDir, dataDir, a, "claude", false); err != nil {
		t.Fatalf("real chat limit beside panel was refused: %v", err)
	}
}

// Item 3: ExecOrchestratorHandoff round-trips both success and OrchestratorBusyError
// (including Loss) through its request/response files, and RunDetachedOrchestratorHandoff
// invokes the helper binary with Setsid and decodes the response.
func TestDetachedOrchestratorHandoffRoundTrip(t *testing.T) {
	t.Run("ExecOrchestratorHandoff busy error with Loss", func(t *testing.T) {
		m, stateDir, dataDir, workDir, _, _ := setupOrchHandoffTest(t, "tmux")
		m.addPane(&handoffPane{id: "%1", sessionKey: "proj", session: "proj", window: "main", dir: workDir, pid: "101", cmd: "claude", box: "draft"})
		_ = agent.WriteStages(filepath.Join(dataDir, "stages"), map[string]agent.Role{"%1": agent.Orchestrator})

		reqPath := filepath.Join(dataDir, "handoff-req-1.json")
		resPath := filepath.Join(dataDir, "handoff-res-1.json")
		raw, _ := json.Marshal(orchHandoffRequest{
			StateDir:  stateDir,
			DataDir:   dataDir,
			Agent:     agent.Agent{Kind: agent.KindClaude, PaneID: "%1", AgentPID: "101", Session: "proj", SessionKey: "proj", WindowName: "main", Path: workDir},
			TargetCLI: "codex",
		})
		if err := os.WriteFile(reqPath, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := ExecOrchestratorHandoff(reqPath, resPath); err != nil {
			t.Fatalf("ExecOrchestratorHandoff: %v", err)
		}
		if _, err := os.Stat(reqPath); !os.IsNotExist(err) {
			t.Fatalf("request file was not removed: %v", err)
		}
		out, err := os.ReadFile(resPath)
		if err != nil {
			t.Fatal(err)
		}
		var resp orchHandoffResponse
		if err := json.Unmarshal(out, &resp); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(resp.BusyReason, "typed text") || resp.BusyLoss != forcedHandoffLoss {
			t.Fatalf("resp = %+v", resp)
		}
	})

	t.Run("RunDetachedOrchestratorHandoff invokes helper and decodes response", func(t *testing.T) {
		_, stateDir, dataDir, workDir, _, _ := setupOrchHandoffTest(t, "tmux")
		helper := filepath.Join(t.TempDir(), "fake-agent-monitor")
		script := "#!/bin/sh\n" +
			"res=\"$5\"\n" +
			"printf '%s' '{\"result\":{\"OldPane\":\"%1\",\"NewPane\":\"%9\",\"FromCLI\":\"claude\",\"ToCLI\":\"codex\",\"ResumeCmd\":\"cd /w && claude --resume x\"}}' > \"$res\"\n"
		if err := os.WriteFile(helper, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		oldExe := handoffExecutable
		handoffExecutable = func() (string, error) { return helper, nil }
		t.Cleanup(func() { handoffExecutable = oldExe })

		res, err := RunDetachedOrchestratorHandoff(stateDir, dataDir, agent.Agent{PaneID: "%1", Path: workDir}, "codex", false)
		if err != nil {
			t.Fatalf("RunDetachedOrchestratorHandoff: %v", err)
		}
		if res.NewPane != "%9" || res.ToCLI != "codex" || !strings.Contains(res.ResumeCmd, "claude --resume x") {
			t.Fatalf("res = %+v", res)
		}
		if leftovers, _ := filepath.Glob(filepath.Join(dataDir, "handoff-res-*.json")); len(leftovers) != 0 {
			t.Fatalf("result file not cleaned up: %v", leftovers)
		}
	})
}

// Item 2: copy mode over a draft and a running turn with a draft both refuse
// and warn that anything typed or running in that tab will be lost.
func TestOrchestratorHandoffCopyModeOverDraftAndRunningTurnWithDraft(t *testing.T) {
	cases := []struct {
		name     string
		setup    func(p *handoffPane, stateDir string)
		wantPart string
	}{
		{
			name: "copy mode over a draft",
			setup: func(p *handoffPane, _ string) {
				p.copyMode = true
				p.box = "hidden draft under copy mode"
			},
			wantPart: "copy mode",
		},
		{
			name: "running turn with a draft",
			setup: func(p *handoffPane, stateDir string) {
				_ = state.Write(stateDir, "1", state.Thinking, time.Now())
				p.box = "queued draft while working"
			},
			wantPart: "working",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m, stateDir, dataDir, workDir, _, _ := setupOrchHandoffTest(t, "tmux")
			p := &handoffPane{id: "%1", sessionKey: "proj", session: "proj", window: "main", dir: workDir, pid: "101", cmd: "claude"}
			tc.setup(p, stateDir)
			m.addPane(p)
			if err := agent.WriteStages(filepath.Join(dataDir, "stages"), map[string]agent.Role{"%1": agent.Orchestrator}); err != nil {
				t.Fatal(err)
			}
			a := agent.Agent{Kind: agent.KindClaude, PaneID: "%1", AgentPID: "101", Session: "proj", SessionKey: "proj", WindowName: "main", Path: workDir}
			_, err := HandoffOrchestrator(stateDir, dataDir, a, "codex", false)
			var busy *OrchestratorBusyError
			if !errors.As(err, &busy) || !strings.Contains(strings.ToLower(busy.Reason), tc.wantPart) || busy.Loss != forcedHandoffLoss {
				t.Fatalf("err = %v, want OrchestratorBusyError(%q, %q)", err, tc.wantPart, forcedHandoffLoss)
			}
			if len(m.opened) != 0 || len(m.closed) != 0 {
				t.Fatalf("refusal mutated panes: opened=%v closed=%v", m.opened, m.closed)
			}
			// Second confirmation (force=true) proceeds.
			if _, err := HandoffOrchestrator(stateDir, dataDir, a, "codex", true); err != nil {
				t.Fatalf("forced handoff failed: %v", err)
			}
		})
	}
}

// Item 4: find Claude's conversation when an editor (child of claude) is in front.
func TestInspectOrchestratorFindsClaudeConversationUnderEditor(t *testing.T) {
	f := newFake(t)
	f.on("ps", "-axo", "100 1 -zsh\\n101 100 claude\\n205 101 nvim /tmp/prompt.md\\n")
	m, stateDir, dataDir, workDir, _, _ := setupOrchHandoffTest(t, "tmux")
	m.addPane(&handoffPane{id: "%1", sessionKey: "proj", session: "proj", window: "main", dir: workDir, pid: "205", cmd: "nvim /tmp/prompt.md"})
	if err := agent.WriteStages(filepath.Join(dataDir, "stages"), map[string]agent.Role{"%1": agent.Orchestrator}); err != nil {
		t.Fatal(err)
	}

	sessDir := filepath.Join(os.Getenv("CLAUDE_CONFIG_DIR"), "sessions")
	projDir := filepath.Join(os.Getenv("CLAUDE_CONFIG_DIR"), "projects", "-proj")
	_ = os.MkdirAll(sessDir, 0o755)
	_ = os.MkdirAll(projDir, 0o755)
	_ = os.WriteFile(filepath.Join(sessDir, "101.json"), []byte(`{"sessionId":"cl-under-ed","cwd":"`+workDir+`"}`), 0o644)
	convPath := filepath.Join(projDir, "cl-under-ed.jsonl")
	_ = os.WriteFile(convPath, []byte(`{"role":"user","content":"editing"}`+"\n"), 0o644)

	a := agent.Agent{Kind: agent.KindClaude, PaneID: "%1", Session: "proj", SessionKey: "proj", WindowName: "main", Path: workDir}
	info := InspectOrchestrator(a)
	if info.ConvFile != convPath || !strings.Contains(info.ResumeCmd, "claude --resume 'cl-under-ed'") {
		t.Fatalf("InspectOrchestrator under editor = %+v, want ConvFile=%q", info, convPath)
	}
	// Non-forced handoff still refuses because editor is in front.
	_, err := HandoffOrchestrator(stateDir, dataDir, a, "codex", false)
	var busy *OrchestratorBusyError
	if !errors.As(err, &busy) || !strings.Contains(busy.Reason, "another program") {
		t.Fatalf("err = %v, want busy(another program)", err)
	}
	// Forced handoff preserves the found conversation file and resume command.
	res, err := HandoffOrchestrator(stateDir, dataDir, a, "codex", true)
	if err != nil {
		t.Fatalf("forced handoff under editor failed: %v", err)
	}
	if res.ConvFile != convPath || !strings.Contains(res.ResumeCmd, "claude --resume 'cl-under-ed'") {
		t.Fatalf("forced res = %+v, want ConvFile=%q", res, convPath)
	}
}
