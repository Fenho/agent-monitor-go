// Package ui is the Bubble Tea layer: the key->update->view loop, periodic
// refresh, spinner animation, and navigation over the board.
//
// The board is one row per project (tmux session): the orchestrator, then its
// workers in the column their state and report put them in. A FREE row on top lists the
// sessions with no agent.
package ui

import (
	"context"
	"fmt"
	"maps"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Fenho/agent-monitor-go/internal/agent"
	"github.com/Fenho/agent-monitor-go/internal/state"
	"github.com/Fenho/agent-monitor-go/internal/tmux"
)

// Config holds the tunables from SPEC.md §10.
type Config struct {
	StateDir        string
	DataDir         string // the backend's records: DATA_DIR, or DATA_DIR/rex under Rex
	ScorecardPath   string // shared by both backends
	RefreshInterval time.Duration
	MinColW         int
	NotesCmd        string // run by n through an interactive Shell, so aliases work
	Shell           string
	// ReadUsage returns what skills/dispatch/usage --json prints; nil runs it.
	ReadUsage func(context.Context) ([]byte, error)
	// Optional overrides for orchestrator handoff; nil uses internal/tmux.
	InstalledCLIs       func() []string
	InspectOrchestrator func(agent.Agent) tmux.OrchestratorInfo
	HandoffOrchestrator func(stateDir, dataDir string, a agent.Agent, cli string, force bool) (tmux.OrchestratorHandoffResult, error)
}

// Model is the dashboard state.
type Model struct {
	withoutTerminal []agent.Project
	progress        *progressView
	handoff         *handoffView
	pendingSelect   string // pane to select after the next refresh (e.g. post-handoff)
	usage           usageState
	cfg             Config
	projects        []agent.Project
	free            []agent.Project // sessions with no agent
	live            []string        // panes whose records to keep (see tmux.Scan)
	stages          map[string]agent.Role
	loaded          bool // true after the first scan finishes
	row             int  // cursor: index into rows()
	col             int  // selected agent within the row (left-to-right), or free session
	frame           int  // spinner animation frame
	w, h            int
	err             error                // scan failure
	saveErr         error                // last failure writing stages/journal/scorecard, shown in the footer
	shipNote        string               // what the last ship did with the worker's worktree, shown in the footer
	digits          string               // grid address typed so far, e.g. "1" or "12"
	shipping        string               // pane id awaiting a verdict to ship
	shipped         map[string]shipState // panes hidden after y/r until a post-ship refresh omits them
	exit            tea.Cmd              // quit or jump waiting for unfinished ships
	exiting         bool                 // input locked while waiting to exit or running a quit/jump cmd
	seq             int                  // orders refreshes against ships
	appliedSeq      int                  // newest sequenced refresh applied
	stickyStage     int                  // preferred board column while moving vertically across project rows
	hasStickyStage  bool
	stickyFlat      int // preferred item index while moving vertically through FREE/STANDING
	hasStickyFlat   bool
}

type shipState struct {
	done bool
	seq  int
}

type (
	spinnerTickMsg struct{}
	refreshTickMsg struct{}
	notesDoneMsg   struct{ err error }
	jumpFailedMsg  struct{ err error }
	shippedMsg     struct {
		pane string
		err  error
		note string // what ship did with the worktree
	}
	refreshedMsg struct {
		withoutTerminal []agent.Project
		projects        []agent.Project
		free            []agent.Project
		live            []string
		focus           []string
		err             error
		seq             int
	}
)

// New builds the initial model.
func New(cfg Config) Model {
	return Model{cfg: cfg, stages: agent.LoadStages(stagesPath(cfg))}
}

func stagesPath(cfg Config) string  { return filepath.Join(cfg.DataDir, "stages") }
func journalPath(cfg Config) string { return filepath.Join(cfg.DataDir, "stage-events") }
func scorecardPath(cfg Config) string {
	if cfg.ScorecardPath != "" {
		return cfg.ScorecardPath
	}
	return filepath.Join(cfg.DataDir, "scorecard.md")
}

func (m Model) Init() tea.Cmd {
	return tea.Batch(m.refresh(), spinnerTick(), refreshTick(m.cfg.RefreshInterval))
}

func (m Model) refresh() tea.Cmd {
	dir, data := m.cfg.StateDir, m.cfg.DataDir
	seq := max(1, m.seq)
	return func() tea.Msg {
		p, free, extra, live, allPanes, err := tmux.ScanBoard(dir, data)
		if err == nil && !tmux.Moving(data) {
			if len(live) > 0 {
				agent.PruneReports(agent.ReportsDir(data), live)
			}
			if tmux.Backend() == "rex" {
				if len(live) > 0 {
					path := filepath.Join(data, "stages")
					_ = agent.SaveStages(path, agent.LoadStages(path), live)
				}
			} else if len(allPanes) > 0 {
				path := filepath.Join(data, "stages")
				_ = agent.SaveStages(path, agent.LoadStages(path), allPanes)
			}
		}
		var focus []string
		if err == nil && !m.loaded && len(p) > 0 {
			focus = tmux.FocusHistory()
		}
		return refreshedMsg{withoutTerminal: extra, projects: p, free: free, live: live, focus: focus, err: err, seq: seq}
	}
}

func (m *Model) nextRefresh() tea.Cmd {
	m.seq = max(1, m.seq) + 1
	return m.refresh()
}

func spinnerTick() tea.Cmd {
	return tea.Tick(120*time.Millisecond, func(time.Time) tea.Msg { return spinnerTickMsg{} })
}

func refreshTick(d time.Duration) tea.Cmd {
	return tea.Tick(d, func(time.Time) tea.Msg { return refreshTickMsg{} })
}

// jumpSession shows a session (tmux: its first window, top-left pane).
func jumpSession(s agent.Project) tea.Cmd {
	return func() tea.Msg {
		if err := tmux.ShowSession(s.SessionKey); err != nil && tmux.Backend() == "rex" {
			return jumpFailedMsg{fmt.Errorf("showing %s: %w", s.Session, err)}
		}
		return tea.Quit()
	}
}

func (m Model) jumpAgent(a agent.Agent) tea.Cmd {
	stateDir := m.cfg.StateDir
	paneKey := strings.TrimPrefix(a.PaneID, "%")
	sessionID := a.SessionID
	paneID := a.PaneID
	return func() tea.Msg {
		if paneID == "" && a.Background {
			opened, err := tmux.OpenClaudeBackground(a)
			if err != nil {
				return jumpFailedMsg{fmt.Errorf("opening background session: %w", err)}
			}
			_ = state.ClearDone(stateDir, sessionID)
			tmux.RememberPane(opened)
			return tea.Quit()
		}
		_ = state.ClearDone(stateDir, paneKey, sessionID)
		// Under Rex, stay open on failure: quitting would look like it worked
		// (tmux quits either way, as it always did).
		if err := tmux.Focus(a.SessionKey, paneID); err != nil {
			if tmux.Backend() == "rex" {
				return jumpFailedMsg{fmt.Errorf("going to %s: %w", a.Label, err)}
			}
			return tea.Quit()
		}
		tmux.RememberPane(paneID)
		return tea.Quit()
	}
}

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.w, m.h = msg.Width, msg.Height
		return m, nil

	case spinnerTickMsg:
		m.frame++
		return m, spinnerTick()

	case refreshTickMsg:
		var read tea.Cmd
		// ponytail: rides the board's tick, so "every minute" is only as fine as REFRESH_INTERVAL
		usageVisible := m.usage.open || (m.handoff != nil && m.handoff.step == handoffPick)
		if usageVisible && time.Since(m.usage.tried) >= usageEvery {
			read = m.startUsage()
		}
		var scan tea.Cmd
		if m.handoff == nil || m.handoff.step != handoffRunning {
			scan = m.nextRefresh()
		}
		return m, tea.Batch(scan, refreshTick(m.cfg.RefreshInterval), read)

	case usageMsg:
		m.gotUsage(msg)
		return m, nil

	case handoffInspectedMsg:
		m.gotHandoffInspected(msg)
		return m, nil

	case handoffDoneMsg:
		return m.gotHandoffDone(msg)

	case refreshedMsg:
		if msg.seq > 0 {
			if msg.seq < m.appliedSeq {
				return m, nil
			}
			m.appliedSeq = msg.seq
		}
		m.err = msg.err
		if msg.err == nil {
			m.stages = agent.LoadStages(stagesPath(m.cfg)) // the CLI writes it while the popup is open
			first := !m.loaded
			m.loaded = true
			m.projects = msg.projects
			m.free = msg.free
			m.withoutTerminal = msg.withoutTerminal
			m.live = msg.live
			for pane, st := range m.shipped {
				if st.done && (msg.seq == 0 || msg.seq >= st.seq) && !hasPane(msg.projects, pane) {
					m.dropShipped(pane)
				}
			}
			if first {
				m.row = slices.IndexFunc(m.rows(), func(id int) bool { return id >= 0 })
				for _, pane := range msg.focus {
					if m.selectPane(pane) {
						break
					}
				}
			}
			if m.pendingSelect != "" {
				m.selectPane(m.pendingSelect)
				m.pendingSelect = ""
			}
			m.clamp()
			if m.progress != nil {
				m.loadProgress()
			}
		}
		return m, nil

	case notesDoneMsg:
		if msg.err != nil {
			m.saveErr = fmt.Errorf("notes: %w", msg.err)
		}
		return m, m.nextRefresh()

	case jumpFailedMsg:
		m.exiting = false
		m.saveErr = msg.err
		return m, m.nextRefresh()

	case shippedMsg:
		if msg.note != "" {
			m.shipNote = msg.note
		}
		if msg.err != nil {
			m.saveErr = msg.err
			m.dropShipped(msg.pane)
			m.exit = nil
			m.exiting = false
			m.clamp()
			return m, m.nextRefresh()
		}
		m.stages = agent.LoadStages(stagesPath(m.cfg)) // a handoff may have moved one since
		delete(m.stages, msg.pane)
		if !tmux.Moving(m.cfg.DataDir) {
			if err := agent.SaveStages(stagesPath(m.cfg), m.stages, m.livePanes()); err != nil {
				m.saveErr = fmt.Errorf("saving stages: %w", err)
				m.exit = nil
				m.exiting = false
			}
		}
		m.seq = max(1, m.seq) + 1
		if _, ok := m.shipped[msg.pane]; ok {
			m.setShipped(msg.pane, shipState{done: true, seq: m.seq})
		}
		if m.exit != nil && !m.shippingInFlight() {
			exit := m.exit
			m.exit = nil
			return m, exit
		}
		return m, m.refresh()

	case tea.KeyMsg:
		return m.handleKey(msg)
	}
	return m, nil
}

// ship records a finished task with the user's verdict in the scorecard and
// closes its pane, then moves its git worktree to the Trash when that is safe.
// The scorecard row is written first: if that fails, the agent is left running.
func (m Model) ship(a agent.Agent, verdict string) tea.Cmd {
	cfg := m.cfg
	return func() tea.Msg {
		rec, err := tmux.Ship(cfg.DataDir, scorecardPath(cfg), a, verdict)
		if err != nil {
			return shippedMsg{pane: a.PaneID, err: err}
		}
		return shippedMsg{pane: a.PaneID, note: strings.Join(tmux.Cleanup(cfg.DataDir, a.PaneID, rec), "; ")}
	}
}

func (m Model) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	k := msg.String()
	// Ignore ctrl+c, q, and all other keys while an orchestrator handoff is
	// running so the user can't quit the dashboard mid-switch.
	if m.handoff != nil && m.handoff.step == handoffRunning {
		return m, nil
	}
	if k == "ctrl+c" {
		return m, tea.Quit
	}
	if m.exiting {
		return m, nil
	}
	if m.handoff != nil {
		return m.handoffKey(k)
	}
	if m.progress != nil {
		return m.progressKey(k)
	}
	if m.usage.open {
		return m.usageKey(k)
	}
	m.shipNote = ""
	if m.shipping != "" { // y accepts, r rejects, any other key cancels
		pane := m.shipping
		m.shipping = ""
		verdict := map[string]string{"y": agent.Accepted, "r": agent.Rejected}[k]
		if a := m.agentByPane(pane); verdict != "" && a != nil && !a.Background && m.roleOf(*a) == agent.Worker {
			m.startShip(pane)
			return m, m.ship(*a, verdict)
		}
		return m, nil
	}
	if len(k) == 1 && k[0] >= '0' && k[0] <= '9' {
		return m.typeDigit(k)
	}
	if m.digits != "" && k == "esc" {
		m.digits = "" // cancel a half-typed address instead of quitting
		return m, nil
	}
	m.digits = ""
	switch k {
	case "u":
		m.usage.open, m.usage.offset = true, 0
		return m, m.startUsage()
	case "p":
		m.progress = &progressView{selected: tmux.Origin()}
		m.loadProgress()
		return m, nil
	case "q", "esc":
		return m.quitOrWait(tea.Quit)
	case "r":
		return m, m.nextRefresh()
	case "n":
		if m.cfg.NotesCmd == "" {
			m.saveErr = fmt.Errorf("n opens notes: set NOTES_CMD (e.g. -e NOTES_CMD=notes on the popup binding)")
			return m, nil
		}
		m.saveErr = nil
		// hands the terminal to the command (e.g. nvim) and comes back when it exits
		c := exec.Command(m.cfg.Shell, "-ic", m.cfg.NotesCmd)
		return m, tea.ExecProcess(c, func(err error) tea.Msg { return notesDoneMsg{err} })
	case "left", "h":
		m.pendingSelect = ""
		m.clearSticky()
		m.hmove(-1)
	case "right", "l":
		m.pendingSelect = ""
		m.clearSticky()
		m.hmove(1)
	case "up", "k":
		m.pendingSelect = ""
		m.vmove(-1)
	case "down", "j":
		m.pendingSelect = ""
		m.vmove(1)
	case "f": // ships a worker; orchestrators and standing agents stay
		if a := m.selectedAgent(); a != nil && a.PaneID != "" && !a.Background && m.roleOf(*a) == agent.Worker {
			m.shipping = a.PaneID
		}
	case "H":
		if a := m.selectedAgent(); a != nil && a.PaneID != "" && !a.Background && m.roleOf(*a) == agent.Orchestrator {
			return m.startHandoff(*a)
		}
	case "o":
		if a := m.selectedAgent(); a != nil && a.PaneID != "" {
			m.toggleRole(a.PaneID, agent.Orchestrator)
		}
	case "s":
		if a := m.selectedAgent(); a != nil && a.PaneID != "" {
			m.toggleRole(a.PaneID, agent.Standing)
		}
	case "enter":
		if a := m.selectedAgent(); a != nil {
			return m.quitOrWait(m.jumpAgent(*a))
		}
		if m.cur() == freeRow && m.col < len(m.free) {
			return m.quitOrWait(jumpSession(m.free[m.col]))
		}
	}
	m.clamp()
	return m, nil
}

func (m *Model) startShip(pane string) {
	m.seq = max(1, m.seq) + 1
	m.setShipped(pane, shipState{seq: m.seq})
	m.saveErr = nil
	m.clamp()
}

func (m *Model) setShipped(pane string, st shipState) {
	next := maps.Clone(m.shipped)
	if next == nil {
		next = map[string]shipState{}
	}
	next[pane] = st
	m.shipped = next
}

func (m *Model) dropShipped(pane string) {
	if _, ok := m.shipped[pane]; !ok {
		return
	}
	next := maps.Clone(m.shipped)
	delete(next, pane)
	if len(next) == 0 {
		next = nil
	}
	m.shipped = next
}

func (m Model) isShipped(pane string) bool {
	if pane == "" {
		return false
	}
	_, ok := m.shipped[pane]
	return ok
}

func (m Model) shippingInFlight() bool {
	for _, st := range m.shipped {
		if !st.done {
			return true
		}
	}
	return false
}

func (m Model) quitOrWait(cmd tea.Cmd) (tea.Model, tea.Cmd) {
	m.exiting = true
	if m.shippingInFlight() {
		m.exit = cmd
		return m, nil
	}
	return m, cmd
}

func hasPane(projects []agent.Project, pane string) bool {
	for _, p := range projects {
		for _, a := range p.Agents {
			if a.PaneID == pane {
				return true
			}
		}
	}
	return false
}

// Row ids: a project index, or one of these.
const (
	noRow         = -4
	freeRow       = -3
	standingRow   = -2
	backgroundRow = -1
)

// rows lists the visible rows top to bottom: FREE, STANDING and BACKGROUND
// when non-empty, then each project that still has a non-standing agent.
func (m Model) rows() []int {
	var r []int
	if len(m.free) > 0 {
		r = append(r, freeRow)
	}
	for _, id := range []int{standingRow, backgroundRow} {
		if len(m.rowAgents(id)) > 0 {
			r = append(r, id)
		}
	}
	for i := range m.projects {
		if len(m.rowAgents(i)) > 0 {
			r = append(r, i)
		}
	}
	return r
}

// cur is the row id under the cursor.
func (m Model) cur() int {
	if r := m.rows(); m.row >= 0 && m.row < len(r) {
		return r[m.row]
	}
	return noRow
}

func (m *Model) clamp() {
	m.row = max(0, min(m.row, len(m.rows())-1))
	n := len(m.rowAgents(m.cur()))
	if m.cur() == freeRow {
		n = len(m.free)
	}
	m.col = max(0, min(m.col, n-1))
}

// Reserved first address digits for the flat rows: 7<i> is the i-th
// BACKGROUND job, 8<i> the i-th STANDING agent, 9<i> the i-th FREE session.
// Board rows therefore stop at 6.
const (
	backgroundDigit = 7
	standingDigit   = 8
	freeDigit       = 9
)

// typeDigit extends the grid address. <row><col> names a cell; when the cell
// holds several tasks a third digit picks one. 8<i>/9<i> name STANDING/FREE
// items. A complete address jumps; one that names nothing is dropped.
// ponytail: one digit per part, so only board rows 0-6 and 10 items per cell
// are addressable; switch to a typed-then-Enter number if that's ever too few.
func (m Model) typeDigit(k string) (tea.Model, tea.Cmd) {
	m.digits += k
	if len(m.digits) < 2 {
		return m, nil
	}
	r, c := int(m.digits[0]-'0'), int(m.digits[1]-'0')
	switch r {
	case freeDigit:
		m.digits = ""
		if c < len(m.free) {
			return m.quitOrWait(jumpSession(m.free[c]))
		}
		return m, nil
	case standingDigit, backgroundDigit:
		m.digits = ""
		if as := m.rowAgents(map[int]int{standingDigit: standingRow, backgroundDigit: backgroundRow}[r]); c < len(as) {
			return m.quitOrWait(m.jumpAgent(as[c]))
		}
		return m, nil
	}
	cell := m.cell(r, c)
	i := 0
	switch {
	case len(cell) > 1 && len(m.digits) == 2:
		return m, nil // wait for the task digit
	case len(m.digits) == 3:
		i = int(m.digits[2] - '0')
	}
	m.digits = ""
	if i >= len(cell) {
		return m, nil
	}
	return m.quitOrWait(m.jumpAgent(cell[i]))
}

// projectRows is the row ids of the visible project rows, top to bottom: the
// first digit of a grid address indexes it.
func (m Model) projectRows() []int {
	return slices.DeleteFunc(m.rows(), func(id int) bool { return id < 0 })
}

// cell is the agents in project row r (0-based among projectRows), column c.
func (m Model) cell(r, c int) []agent.Agent {
	pr := m.projectRows()
	if r >= len(pr) {
		return nil
	}
	return slices.DeleteFunc(m.rowAgents(pr[r]), func(a agent.Agent) bool { return m.colOf(a) != c })
}

// hmove moves the cursor left (d=-1) or right (d=1): on FREE/STANDING it steps
// through the flat list; on project rows it jumps to the next non-empty
// column, keeping the vertical offset within stacked cells when possible.
func (m *Model) hmove(d int) {
	as := m.rowAgents(m.cur())
	if m.cur() < 0 || m.col < 0 || m.col >= len(as) {
		m.col += d
		return
	}
	st := m.colOf(as[m.col])
	pos := 0
	for i := m.col - 1; i >= 0 && m.colOf(as[i]) == st; i-- {
		pos++
	}
	target := -1
	for _, a := range as {
		c := m.colOf(a)
		if (d > 0 && c > st && (target < 0 || c < target)) ||
			(d < 0 && c < st && (target < 0 || c > target)) {
			target = c
		}
	}
	if target < 0 {
		return
	}
	var idxs []int
	for i, a := range as {
		if m.colOf(a) == target {
			idxs = append(idxs, i)
		}
	}
	m.col = idxs[min(pos, len(idxs)-1)]
}

func (m *Model) clearSticky() {
	m.hasStickyStage = false
	m.hasStickyFlat = false
}

// vmove moves the cursor up (d=-1) or down (d=1): first through the cards
// stacked in the same cell, then to the next row, keeping a sticky preferred
// column (like an IDE's curswant) across rows that lack that column and across
// FREE/STANDING flat rows.
func (m *Model) vmove(d int) {
	if m.cur() < 0 { // FREE/STANDING are flat lists
		if !m.hasStickyFlat {
			m.stickyFlat, m.hasStickyFlat = m.col, true
		}
		oldRow, oldCol := m.row, m.col
		m.row += d
		m.clamp()
		if m.row == oldRow {
			m.col = oldCol
			return
		}
		m.landOnRow(d)
		return
	}
	as := m.rowAgents(m.cur())
	if m.col < 0 || m.col >= len(as) {
		m.row += d
		return
	}
	st := m.colOf(as[m.col])
	if !m.hasStickyStage {
		m.stickyStage, m.hasStickyStage = st, true
	}
	if n := m.col + d; n >= 0 && n < len(as) && m.colOf(as[n]) == st {
		m.col = n
		return
	}
	oldRow, oldCol := m.row, m.col
	m.row += d
	m.clamp()
	if m.row == oldRow { // already at the top/bottom row
		m.col = oldCol
		return
	}
	m.landOnRow(d)
}

func (m *Model) landOnRow(d int) {
	if m.cur() < 0 { // landed on FREE or STANDING
		if m.hasStickyFlat {
			m.col = m.stickyFlat
		} else {
			m.col = 0
		}
		m.clamp()
		return
	}
	if !m.hasStickyStage {
		m.col = 0
		return
	}
	best, bestDist := 0, 99
	for i, a := range m.rowAgents(m.cur()) {
		dist := abs(m.colOf(a) - m.stickyStage)
		// going down lands on a cell's top card, going up on its bottom one
		if dist < bestDist || (d < 0 && dist == bestDist) {
			best, bestDist = i, dist
		}
	}
	m.col = best
}

func abs(x int) int { return max(x, -x) }

// toggleRole gives an agent the role, or makes it a worker again if it
// already has it.
func (m *Model) toggleRole(pane string, r agent.Role) {
	if a := m.agentByPane(pane); a != nil && m.roleOf(*a) == r {
		r = agent.Worker
	}
	m.setRole(pane, r)
}

// setRole saves an agent's role and keeps the cursor on its card, which may
// have moved column or row. A project has one orchestrator: a new one
// replaces the old.
func (m *Model) setRole(pane string, r agent.Role) {
	m.clearSticky()
	m.stages = agent.LoadStages(stagesPath(m.cfg)) // a handoff may have moved one since
	if r == agent.Worker {
		delete(m.stages, pane)
	} else {
		m.stages[pane] = r
	}
	for _, p := range m.projects {
		if r == agent.Orchestrator && slices.ContainsFunc(p.Agents, func(a agent.Agent) bool { return a.PaneID == pane }) {
			for _, o := range p.Agents {
				if o.PaneID != pane && m.stages[o.PaneID] == agent.Orchestrator {
					delete(m.stages, o.PaneID)
				}
			}
		}
	}
	m.saveErr = nil
	if err := agent.LogStage(journalPath(m.cfg), pane, r, time.Now()); err != nil {
		m.saveErr = fmt.Errorf("journaling role: %w", err)
	}
	if err := agent.SaveStages(stagesPath(m.cfg), m.stages, m.livePanes()); err != nil {
		m.saveErr = fmt.Errorf("saving stages: %w", err)
	}
	m.selectPane(pane)
}

func (m *Model) selectPane(pane string) bool {
	for ri, id := range m.rows() {
		if ci := slices.IndexFunc(m.rowAgents(id), func(a agent.Agent) bool { return a.PaneID == pane }); ci >= 0 {
			m.row, m.col = ri, ci
			return true
		}
	}
	return false
}

// livePanes is the panes whose roles to keep: the snapshot's panes plus every
// role already on disk (so pressing o/s before the board scans a new pane from
// a handoff never erases its role; refresh prunes panes that are really gone).
func (m Model) livePanes() []string {
	live := append(agent.PaneIDs(m.projects), m.live...)
	for id := range agent.LoadStages(stagesPath(m.cfg)) {
		live = append(live, id)
	}
	return live
}

func (m Model) roleOf(a agent.Agent) agent.Role { return m.stages[a.PaneID] }

// colOf is an agent's board column; standing agents have none (own row).
func (m Model) colOf(a agent.Agent) int {
	if m.roleOf(a) == agent.Orchestrator {
		return agent.ColOrchestrator
	}
	return agent.WorkerColumn(a.State, a.Report)
}

// rowAgents is a row's agents in on-screen order. Projects: their non-standing
// agents by column, then scan order. STANDING: standing agents of every
// project. BACKGROUND: Claude background jobs no pane is attached to.
func (m Model) rowAgents(id int) []agent.Agent {
	var as []agent.Agent
	switch {
	case id == standingRow || id == backgroundRow:
		for _, p := range m.projects {
			for _, a := range p.Agents {
				if !m.isShipped(a.PaneID) && detached(a) == (id == backgroundRow) && (id == backgroundRow || m.roleOf(a) == agent.Standing) {
					as = append(as, a)
				}
			}
		}
	case id >= 0 && id < len(m.projects):
		for _, a := range m.projects[id].Agents {
			if !m.isShipped(a.PaneID) && m.roleOf(a) != agent.Standing && !detached(a) {
				as = append(as, a)
			}
		}
		slices.SortStableFunc(as, func(a, b agent.Agent) int { return m.colOf(a) - m.colOf(b) })
	}
	return as
}

// detached is a Claude background job no pane is attached to.
func detached(a agent.Agent) bool { return a.Background && a.PaneID == "" }

func (m Model) hasVisibleAgents() bool {
	for _, p := range m.projects {
		for _, a := range p.Agents {
			if !m.isShipped(a.PaneID) {
				return true
			}
		}
	}
	return false
}

func (m Model) agentByPane(pane string) *agent.Agent {
	if m.isShipped(pane) {
		return nil
	}
	for _, p := range m.projects {
		for _, a := range p.Agents {
			if a.PaneID == pane {
				return &a
			}
		}
	}
	return nil
}

func (m Model) selectedAgent() *agent.Agent {
	as := m.rowAgents(m.cur())
	if m.col < 0 || m.col >= len(as) {
		return nil
	}
	return &as[m.col]
}

func (m Model) View() string { return m.view() }
