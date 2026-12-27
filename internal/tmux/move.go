package tmux

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Fenho/agent-monitor-go/internal/agent"
	"github.com/Fenho/agent-monitor-go/internal/state"
)

// Move reopens the agents of a tmux session in the Rex session of the same
// name, with their conversations, roles and worker records. It reads tmux
// and acts on Rex through its own backends, never the one in use (mux).
// Without yes it only prints what it would do. It moves all agents or none:
// one that is working, at a question, not its pane's foreground program, or
// whose conversation can't be told blocks the move. Per agent, workers first
// and the orchestrator last: its tmux pane is set to remain on exit, the
// agent ends by SIGTERM, and its conversation resumes in a new Rex window; if
// that fails it resumes back in its tmux pane and Move stops, so running it
// again moves the rest. tmux panes are never closed.
func Move(tmuxData, rexData, stateDir, session string, yes bool, w io.Writer) error {
	src, dst := tmuxMux{}, rexMux{dataDir: rexData, stateDir: stateDir}
	if !dst.alive() {
		return errors.New("Rex isn't running (agent-monitor never starts it): open Rex, then move again")
	}
	panes, err := src.listPanes()
	if err != nil {
		return err
	}
	panes = slices.DeleteFunc(panes, func(p pane) bool { return p.session != session })
	if len(panes) == 0 {
		return fmt.Errorf("no tmux session %q", session)
	}
	if runsHere(panes) {
		return fmt.Errorf("move runs from tmux session %q: run it from another session or from Rex", session)
	}
	projects, _, _, err := scan(src, stateDir, tmuxData, true, nil)
	if err != nil {
		return err
	}
	var agents []agent.Agent
	for _, p := range projects {
		if p.SessionKey == session {
			agents = p.Agents
		}
	}
	key, err := rexSessionLabeled(session)
	if err != nil {
		return err
	}

	items, stay := moveItems(agents, panes, agent.LoadStages(filepath.Join(tmuxData, "stages")))
	target := "a new Rex session"
	if key != "" {
		target = "Rex session " + key
	}
	fmt.Fprintf(w, "tmux session %s → %s named %s:\n", session, target, session)
	var blocked []string
	for _, it := range items {
		fmt.Fprintf(w, "  %s\n", it)
		if it.blocker != "" {
			blocked = append(blocked, it.a.WindowName+" "+it.blocker)
		}
	}
	for _, s := range stay {
		fmt.Fprintf(w, "  %s: stays in tmux\n", s)
	}
	switch {
	case len(blocked) > 0:
		return fmt.Errorf("nothing moved: %s", strings.Join(blocked, "; "))
	case len(items) == 0:
		return fmt.Errorf("no agent to move in tmux session %q", session)
	case !yes:
		fmt.Fprintln(w, "dry run: nothing changed. Run again with --yes to move.")
		return nil
	}

	unlock, err := lockMove(rexData)
	if err != nil {
		return err
	}
	defer unlock()
	if err := moveProgress(tmuxData, session, key, true); err != nil {
		return err
	}
	var moved []movedPane
	defer func() { finishMove(w, tmuxData, rexData, stateDir, session, moved) }()
	for _, it := range items {
		m, err := moveOne(src, dst, tmuxData, rexData, stateDir, session, &key, it)
		if m.nu != "" {
			moved = append(moved, m) // it runs in Rex: settle its records whatever else failed
		}
		if err != nil {
			return fmt.Errorf("%w\nmoved before it: %d agent(s). Run `agent-monitor move %s --yes` again to move the rest", err, len(moved), session)
		}
		if len(moved) == len(items) {
			if err := moveProgress(tmuxData, session, key, false); err != nil {
				return fmt.Errorf("agents moved but progress: %w", err)
			}
		}
		fmt.Fprintf(w, "moved %s (%s) → Rex %s\n", it.a.WindowName, it.kind(), m.nu)
	}
	return nil
}

// moveItem is one agent pane to move, and what blocks it.
type moveItem struct {
	a       agent.Agent
	role    agent.Role
	dir     string // where it resumes
	sid     string // its conversation; "" for a never-used Codex, which opens fresh
	line    string // the command that resumes it, without cd
	blocker string
}

func (it moveItem) kind() string {
	if it.a.Kind == agent.KindAntigravity {
		return "agy"
	}
	return string(it.a.Kind)
}

func (it moveItem) String() string {
	conv := "conversation " + it.sid
	if it.sid == "" {
		conv = "never used: opens a fresh " + it.kind()
	}
	role := strings.ToLower(it.role.String())
	if it.role == agent.Worker && it.a.Report == nil {
		role = "no role"
	}
	s := fmt.Sprintf("%s (%s, %s) in %s, %s", it.a.WindowName, it.kind(), role, it.dir, conv)
	if it.blocker != "" {
		return s + ": BLOCKED, " + it.blocker
	}
	return s + ": moves"
}

// moveItems decides, for the session's agents, what moves (orchestrator last)
// and what stays in tmux: other panes and background Claude sessions.
func moveItems(agents []agent.Agent, panes []pane, roles map[string]agent.Role) (items []moveItem, stay []string) {
	procs := snapshotProcs()
	titles := map[string]string{}
	for _, p := range panes {
		titles[p.id] = p.title
	}
	isAgent := map[string]bool{}
	for _, a := range agents {
		if a.Background {
			stay = append(stay, "background Claude "+a.Title)
			continue
		}
		isAgent[a.PaneID] = true
		it := moveItem{a: a, role: roles[a.PaneID], dir: a.Path, sid: a.SessionID}
		switch a.Kind {
		case agent.KindClaude:
			var cs claudeSession
			data, err := os.ReadFile(filepath.Join(claudeDir(), "sessions", a.AgentPID+".json"))
			if err != nil || json.Unmarshal(data, &cs) != nil || cs.SessionID == "" {
				it.blocker = "has no Claude session file, so its conversation is unknown"
			}
			it.sid = cs.SessionID
			if cs.Cwd != "" {
				it.dir = cs.Cwd
			}
			if t, _ := filepath.Glob(filepath.Join(claudeDir(), "projects", "*", cs.SessionID+".jsonl")); it.blocker == "" && len(t) == 0 {
				it.sid = "" // never typed into: no transcript to resume
			}
		case agent.KindCodex:
			prefix := codexThreadPrefix(titles[a.PaneID])
			switch {
			case it.sid != "":
			case prefix == "":
				it.blocker = `shows no thread id in its title, so its conversation is unknown (put "thread-id" first in tui.terminal_title in ~/.codex/config.toml)`
			case codexUsed(prefix):
				it.blocker = "has a conversation agent-monitor can't name (thread " + prefix + "...)"
			}
		default:
			if it.sid == "" {
				it.blocker = "has no conversation id agent-monitor can find"
			}
		}
		switch {
		case a.State == state.Thinking:
			it.blocker = "is working"
		case a.State == state.Waiting:
			it.blocker = "is waiting on a question"
		case !foreground(a.AgentPID):
			it.blocker = "is not its pane's foreground program (suspended, or under another program)"
		}
		it.line = resumeLine(a.Kind, it.sid, agentFlags(a.Kind, argvOf(a.AgentPID, procs.cmd[a.AgentPID])))
		items = append(items, it)
	}
	slices.SortStableFunc(items, func(x, y moveItem) int {
		return boolInt(x.role == agent.Orchestrator) - boolInt(y.role == agent.Orchestrator)
	})
	for _, p := range panes {
		if what := p.command; !isAgent[p.id] {
			if p.dead {
				what = "ended"
			}
			stay = append(stay, fmt.Sprintf("%s.%s (%s)", p.windowName, p.paneIndex, what))
		}
	}
	return items, stay
}

// codexUsed says whether a rollout file exists for the thread whose id starts
// with prefix: Codex writes one once the thread is typed into.
func codexUsed(prefix string) bool {
	m, _ := filepath.Glob(filepath.Join(envDir("CODEX_HOME", ".codex"), "sessions", "*", "*", "*", "rollout-*"+prefix+"*.jsonl"))
	return len(m) > 0
}

// lockMove keeps two moves from running at once (they would both create the
// Rex session).
func lockMove(rexData string) (func(), error) {
	if err := os.MkdirAll(rexData, 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(rexData, "move.lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, errors.New("another move is running")
	}
	return func() { f.Close() }, nil
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// foreground says whether pid is its terminal's foreground process group.
func foreground(pid string) bool {
	out, err := exec.Command("ps", "-o", "pgid=,tpgid=", "-p", pid).Output()
	f := strings.Fields(string(out))
	return err == nil && len(f) == 2 && f[0] == f[1]
}

// runsHere says whether this process runs inside one of panes: under its
// shell, or as the Codex thread it shows (Codex runs commands in a daemon).
func runsHere(panes []pane) bool {
	chain := snapshotProcs().ancestors(strconv.Itoa(os.Getpid()))
	var listing strings.Builder
	for _, p := range panes {
		if slices.Contains(chain, p.pid) {
			return true
		}
		listing.WriteString(p.id + "\t" + p.title + "\n")
	}
	id := os.Getenv("CODEX_THREAD_ID")
	return id != "" && paneForThread(listing.String(), id) != ""
}

// rexSessionLabeled is the id of the one Rex session labeled label, or "".
func rexSessionLabeled(label string) (string, error) {
	var ls struct{ Sessions []rexSession }
	if err := rexJSON(&ls, "ls", "--json"); err != nil {
		return "", err
	}
	var ids []string
	for _, s := range ls.Sessions {
		if s.Label == label {
			ids = append(ids, s.ID)
		}
	}
	if len(ids) > 1 {
		return "", fmt.Errorf("%d Rex sessions are named %s (%s): rename all but one, then move again", len(ids), label, strings.Join(ids, ", "))
	}
	if len(ids) == 0 {
		return "", nil
	}
	return ids[0], nil
}

// Timing of a move; tests shorten them.
var (
	moveWait   = 20 * time.Second       // for an agent to exit, or to start
	movePoll   = 250 * time.Millisecond // between looks
	moveSettle = 3 * time.Second        // a started agent must still run after this
	moveRetry  = 3 * time.Second        // before records are checked a second time
	endAgent   = func(pid string) error { n, _ := strconv.Atoi(pid); return syscall.Kill(n, syscall.SIGTERM) }
	pidAlive   = func(pid string) bool {
		n, err := strconv.Atoi(pid)
		return err == nil && n > 0 && syscall.Kill(n, 0) != syscall.ESRCH
	}
)

// movedPane is an agent moved from tmux pane old to Rex block nu, with its
// records as they were in tmux.
type movedPane struct {
	old, nu, window string
	rec             paneRecords
}

// moveOne moves one agent; *key is the Rex session, created on first use.
func moveOne(src tmuxMux, dst rexMux, tmuxData, rexData, stateDir, session string, key *string, it moveItem) (movedPane, error) {
	old, kind := it.a.PaneID, it.a.Kind
	m := movedPane{old: old, window: it.a.WindowName, rec: readRecords(tmuxData, old)}
	// The scan may be a minute old by now: look again just before ending it.
	scr := src.capture(old)
	st := state.FromPane(scr)
	if kind == agent.KindCodex {
		st = state.FromCodexPane(scr)
	}
	if st == state.Thinking || st == state.Waiting || !foreground(it.a.AgentPID) {
		return m, fmt.Errorf("%s got busy since the scan (working, at a question, or not in the foreground): it still runs in tmux", it.a.WindowName)
	}
	if _, err := tmuxOut("set-option", "-p", "-t", old, "remain-on-exit", "on"); err != nil {
		return m, err
	}
	if err := endAgent(it.a.AgentPID); err != nil {
		return m, fmt.Errorf("ending %s (pid %s): %w", it.a.WindowName, it.a.AgentPID, err)
	}
	if !waitFor(func() bool { return !pidAlive(it.a.AgentPID) }) {
		return m, fmt.Errorf("%s (pid %s) did not exit on SIGTERM: it still runs in tmux", it.a.WindowName, it.a.AgentPID)
	}

	nu, newPID, err := openInRex(dst, session, key, it)
	if errors.Is(err, errMayRunInRex) {
		return m, err // resumed in tmux too, it would run twice
	}
	if err != nil {
		putBack(tmuxData, old, m.rec) // a tmux dashboard prunes them while no agent runs there
		// Without the flags too: a flag read wrong may be why Rex failed.
		for _, line := range slices.Compact([]string{it.line, resumeLine(kind, it.sid, nil)}) {
			if _, rerr := tmuxOut("respawn-pane", "-k", "-t", old, "-c", it.dir, line); rerr != nil {
				continue
			}
			if _, ok := waitAgent(src, old, kind); ok {
				return m, fmt.Errorf("%w; restored %s in tmux (pane %s)", err, it.a.WindowName, old)
			}
		}
		return m, fmt.Errorf("%w; and resuming it back in tmux pane %s failed too (resume it by hand: cd %s && %s)", err, old, shellQuote(it.dir), it.line)
	}
	m.nu = nu
	if err := agent.MovePane(tmuxData, rexData, stateDir, old, nu); err != nil {
		return m, fmt.Errorf("%s runs in Rex %s, but its records did not all move: %w", it.a.WindowName, nu, err)
	}
	if kind == agent.KindCodex && it.sid != "" {
		if err := agent.SetKV(filepath.Join(rexData, "codex-sessions"), nu, newPID+" "+it.sid); err != nil {
			return m, err
		}
	}
	if m.rec.report != nil {
		copyPrompts(tmuxData, rexData, session, *key, it.a.WindowName)
	}
	return m, nil
}

// openInRex resumes it in a new window of Rex session *key (creating it when
// "") and returns the block and the agent's pid once it runs there.
func openInRex(dst rexMux, session string, key *string, it moveItem) (block, pid string, err error) {
	if *key == "" {
		*key, block, err = dst.newSession(session, it.a.WindowName, it.dir, it.line)
	} else {
		block, err = dst.openWindow(*key, it.a.WindowName, it.dir, it.line)
	}
	if err != nil {
		return "", "", fmt.Errorf("opening %s in Rex: %w", it.a.WindowName, err)
	}
	pid, ok := waitAgent(dst, block, it.a.Kind)
	if !ok {
		if cerr := dst.close(block); cerr != nil {
			return "", "", fmt.Errorf("%s did not start in Rex (%s), and its block %s did not close (%v): %w", it.a.WindowName, it.line, block, cerr, errMayRunInRex)
		}
		return "", "", fmt.Errorf("%s did not start in Rex (%s)", it.a.WindowName, it.line)
	}
	return block, pid, nil
}

// errMayRunInRex: an agent's Rex block may still run it, so it isn't resumed in tmux.
var errMayRunInRex = errors.New("look there before resuming it anywhere")

// putBack writes a pane's role and report again where they were pruned.
func putBack(dataDir, id string, rec paneRecords) {
	stages := filepath.Join(dataDir, "stages")
	if roles := agent.LoadStages(stages); rec.role != agent.Worker && roles[id] != rec.role {
		roles[id] = rec.role
		_ = agent.WriteStages(stages, roles)
	}
	if key := strings.TrimPrefix(id, "%"); rec.report != nil && agent.ReadReport(agent.ReportsDir(dataDir), key) == nil {
		_ = os.MkdirAll(agent.ReportsDir(dataDir), 0o755)
		_ = os.WriteFile(filepath.Join(agent.ReportsDir(dataDir), key), rec.report, 0o644)
	}
}

func waitFor(ok func() bool) bool {
	for end := time.Now().Add(moveWait); ; time.Sleep(movePoll) {
		if ok() {
			return true
		}
		if time.Now().After(end) {
			return false
		}
	}
}

// waitAgent waits for an agent of kind to run in the pane,
// and to still run moveSettle later (a resume that fails exits at once).
func waitAgent(m Mux, id string, kind agent.Kind) (string, bool) {
	var pid string
	found := func() bool {
		root, _ := m.panePID(id)
		p, k := snapshotProcs().paneAgent(m, root)
		pid = p
		return p != "" && k == kind
	}
	if !waitFor(found) {
		return "", false
	}
	first := pid
	time.Sleep(moveSettle)
	return pid, found() && pid == first
}

// paneRecords is what the dashboards prune about a pane (role and report),
// read before a move so they can be written again if pruned in between.
type paneRecords struct {
	role   agent.Role
	report []byte
}

func readRecords(dataDir, id string) paneRecords {
	r := paneRecords{role: agent.LoadStages(filepath.Join(dataDir, "stages"))[id]}
	r.report, _ = os.ReadFile(filepath.Join(agent.ReportsDir(dataDir), strings.TrimPrefix(id, "%")))
	return r
}

// settleRecords makes Rex hold m's records under its new block and tmux none
// under its old pane.
func settleRecords(tmuxData, rexData string, m movedPane) error {
	putBack(rexData, m.nu, m.rec)
	var errs []error
	stages := filepath.Join(tmuxData, "stages")
	if roles := agent.LoadStages(stages); roles[m.old] != agent.Worker {
		delete(roles, m.old)
		errs = append(errs, agent.WriteStages(stages, roles))
	}
	if err := os.Remove(filepath.Join(agent.ReportsDir(tmuxData), strings.TrimPrefix(m.old, "%"))); err != nil && !os.IsNotExist(err) {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// copyPrompts copies a worker's saved prompts to Rex, named for the Rex
// session, so handoff there finds them.
func copyPrompts(tmuxData, rexData, session, key, window string) {
	pre := filepath.Join(tmuxData, "prompts", safeName(session)+"-"+safeName(window)+"-")
	saved, _ := filepath.Glob(pre + "*.md")
	for _, p := range saved {
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		to := filepath.Join(rexData, "prompts", safeName(key)+"-"+safeName(window)+"-"+strings.TrimPrefix(p, pre))
		if os.MkdirAll(filepath.Dir(to), 0o755) == nil {
			_ = os.WriteFile(to, data, 0o644)
		}
	}
}

// finishMove, for whatever moved: settles records (twice, a dashboard refresh
// apart, since a Rex dashboard prunes blocks its scan didn't see), drops the
// moved panes from tmux-resurrect's resume file, starts the Rex watch for
// moved workers, and lists the tmux panes left behind.
func finishMove(w io.Writer, tmuxData, rexData, stateDir, session string, moved []movedPane) {
	if len(moved) == 0 {
		return
	}
	for i := range 2 {
		if i > 0 {
			time.Sleep(moveRetry)
		}
		for _, m := range moved {
			if err := settleRecords(tmuxData, rexData, m); err != nil {
				fmt.Fprintf(w, "records of %s: %v\n", m.window, err)
			}
		}
	}
	old := map[string]bool{}
	worker := false
	for _, m := range moved {
		old[m.old] = true
		worker = worker || m.rec.report != nil
	}
	if err := dropResume(filepath.Join(tmuxData, "resume"), old); err != nil {
		fmt.Fprintf(w, "tmux-resurrect resume file: %v\n", err)
	}
	if worker {
		startRexWatch()
	}
	if undelivered(rexData) {
		startDeliver("rex")
	}
	var ids []string
	for _, m := range moved {
		ids = append(ids, m.old)
	}
	fmt.Fprintf(w, "left in tmux: panes %s, their agents ended. Close tmux session %s when you're happy: tmux kill-session -t =%s\n",
		strings.Join(ids, " "), session, session)
}

// dropResume removes the resume-file lines of panes old.
func dropResume(path string, old map[string]bool) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil // no tmux-resurrect
	}
	var keep []string
	for _, line := range strings.Split(strings.TrimRight(string(data), "\n"), "\n") {
		if f := strings.Split(line, "\t"); len(f) > 3 && old[f[3]] {
			continue
		}
		keep = append(keep, line)
	}
	out := strings.Join(keep, "\n")
	if out != "" {
		out += "\n"
	}
	if out == string(data) {
		return nil
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(out), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
