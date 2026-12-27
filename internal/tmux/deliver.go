package tmux

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/Fenho/agent-monitor-go/internal/agent"
	"github.com/Fenho/agent-monitor-go/internal/state"
)

// Deliver is the only thing that types a report into an orchestrator. A worker's
// record carries the mark (Report.Pending); the line is built from the record at
// delivery, so a report that was replaced or cleared is never typed.

var (
	deliverEvery = 2 * time.Second
	keyDelay     = 300 * time.Millisecond // for a key press to show on screen
)

// lostAfter is how many looks in a row may fail to find a session before its
// report is given up as unsent (its worker's pane and its session are gone).
const lostAfter = 30

// Deliver types waiting reports into their orchestrators, oldest first and one
// at a time, and returns when none is waiting. Only one runs per data dir: a
// second returns at once.
func Deliver(stateDir, dataDir string) error {
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return err
	}
	for {
		if done, err := deliverAll(stateDir, dataDir); err != nil || !done {
			return err
		}
		// A report filed just before the lock went free found it taken.
		if len(waitingReports(dataDir)) == 0 {
			return nil
		}
	}
}

// deliverAll runs until nothing is waiting. It is false when another process
// has the lock or the server went away.
func deliverAll(stateDir, dataDir string) (bool, error) {
	lock, err := os.OpenFile(filepath.Join(dataDir, "deliver.lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return false, err
	}
	defer lock.Close() // the kernel drops the lock when the process dies
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); errors.Is(err, syscall.EWOULDBLOCK) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	d := deliverer{stateDir: stateDir, dataDir: dataDir, settled: map[string]bool{}, woken: map[string]bool{}, lost: map[string]int{}}
	// Left by a sender that died: Enter may have been pressed.
	for key, r := range agent.LoadReports(agent.ReportsDir(dataDir)) {
		if r.Pending == agent.PendingTyping {
			if err := d.mark(key, agent.PendingTyping, agent.PendingUnsent); err != nil {
				return false, err
			}
		}
	}
	for misses := 0; len(waitingReports(dataDir)) > 0; time.Sleep(deliverEvery) {
		if !mux.alive() {
			if misses++; misses >= 3 { // Rex may be restarting
				return false, nil
			}
			continue
		}
		misses = 0
		if err := d.step(); err != nil {
			return false, err
		}
	}
	return true, nil
}

// waitingReports is the keys of the records to deliver, oldest first.
func waitingReports(dataDir string) []string {
	rs := agent.LoadReports(agent.ReportsDir(dataDir))
	var keys []string
	for k, r := range rs {
		if r.Pending == agent.PendingWaiting {
			keys = append(keys, k)
		}
	}
	slices.SortFunc(keys, func(a, b string) int {
		return cmp.Or(cmp.Compare(rs[a].PendingAt, rs[b].PendingAt), cmp.Compare(a, b))
	})
	return keys
}

// undelivered: Deliver has work, if only a mark left by a sender that died.
func undelivered(dataDir string) bool {
	for _, r := range agent.LoadReports(agent.ReportsDir(dataDir)) {
		if r.Pending == agent.PendingWaiting || r.Pending == agent.PendingTyping {
			return true
		}
	}
	return false
}

// lockMoveShared acquires a shared non-blocking lock on move.lock so a step
// finishes (including typing and pressing Enter) before a move or orchestrator
// handoff can proceed. ok is false when a move or handoff holds the exclusive lock.
func lockMoveShared(dataDir string) (unlock func(), ok bool, err error) {
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return nil, false, err
	}
	f, err := os.OpenFile(filepath.Join(dataDir, "move.lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, false, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB); errors.Is(err, syscall.EWOULDBLOCK) {
		f.Close()
		return nil, false, nil
	} else if err != nil {
		f.Close()
		return nil, false, err
	}
	return func() { f.Close() }, true, nil
}

// Moving reports whether a move or orchestrator handoff currently holds the
// exclusive move.lock for dataDir.
func Moving(dataDir string) bool {
	f, err := os.Open(filepath.Join(dataDir, "move.lock"))
	if err != nil {
		return false
	}
	defer f.Close()
	return errors.Is(syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB), syscall.EWOULDBLOCK)
}

type deliverer struct {
	stateDir, dataDir string
	settled           map[string]bool // orchestrator -> free at the last look too
	woken             map[string]bool // orchestrator -> i was pressed to leave vim normal mode
	lost              map[string]int  // record -> looks in a row that found no session
}

// mark moves a record from one Pending to another; anything else means the
// record was replaced or cleared meanwhile, and it stays as it is.
func (d deliverer) mark(key, from, to string) error {
	return agent.UpdateReport(agent.ReportsDir(d.dataDir), key, func(r *agent.Report) *agent.Report {
		if r == nil || r.Pending != from {
			return nil
		}
		r.Pending = to
		return r
	})
}

// paneOf is the pane id a record's file is named after.
func paneOf(key string) string {
	if mux.Name() == "rex" {
		return key
	}
	return "%" + key
}

// step looks at each orchestrator that has reports waiting, once, and gives it
// the oldest if it is free. Its errors are about records, not panes.
// Each waiting report acquires a shared move.lock for the duration of its
// check and delivery so move/handoff waits at most one delivery rather than
// across every session.
func (d deliverer) step() error {
	seen := map[string]bool{}
	for _, key := range waitingReports(d.dataDir) {
		unlock, ok, err := lockMoveShared(d.dataDir)
		if err != nil || !ok {
			return err
		}
		err = d.stepOne(key, seen)
		unlock()
		if err != nil {
			return err
		}
	}
	return nil
}

func (d deliverer) stepOne(key string, seen map[string]bool) error {
	r := agent.ReadReport(agent.ReportsDir(d.dataDir), key)
	if r == nil {
		return nil
	}
	skey, _, err := mux.sessionOf(paneOf(key))
	if err != nil || skey == "" { // the worker's pane closed after it reported
		skey = r.SessionKey
	}
	orch, err := orchestratorOf(d.dataDir, skey, paneOf(key))
	if err != nil {
		if d.lost[key]++; d.lost[key] >= lostAfter {
			if err := d.mark(key, agent.PendingWaiting, agent.PendingUnsent); err != nil {
				return err
			}
		}
		return nil
	}
	delete(d.lost, key)
	if orch == "" {
		return d.mark(key, agent.PendingWaiting, "")
	}
	if seen[orch] {
		return nil
	}
	seen[orch] = true
	return d.offer(key, orch)
}

// view is one look at an orchestrator.
type view struct {
	pid   string
	kind  agent.Kind
	shell bool // no agent there: a shell, or nothing
	idle  bool // an agent whose turn is over, taking keys
	box   inputBox
	found bool // its input box is on screen
}

func (v view) free() bool { return v.idle && v.found && v.box.empty(v.kind) }

// look reads an orchestrator's pane. conversation is the other name its hooks
// may file its state under, if known.
func (d deliverer) look(orch, conversation string) view {
	pid, cmd, err := mux.front(orch)
	if err != nil {
		return view{}
	}
	v := view{pid: pid, kind: classifyCmd(cmd)}
	if v.kind == "" {
		// Anything else in front may be the agent's own (the user's editor,
		// opened from the prompt): not free, but not gone.
		v.shell = pid == "" || isShell(cmd)
		return v
	}
	if mux.busy(orch) {
		return v
	}
	lines := parseStyled(mux.captureStyled(orch))
	v.box, v.found = findBox(v.kind, lines)
	var plain strings.Builder
	for _, l := range lines[max(0, len(lines)-60):] {
		plain.WriteString(l.String() + "\n")
	}
	st, ts := state.ReadNewest(d.stateDir, strings.TrimPrefix(orch, "%"), conversation)
	screen := paneState(v.kind, plain.String())
	st, ts = resolveState(st, ts, screen)
	v.idle = turnOver(v.kind, st, ts, screen)
	return v
}

func isShell(cmd string) bool {
	f := strings.Fields(cmd)
	if len(f) == 0 {
		return true
	}
	return slices.Contains([]string{"sh", "bash", "zsh", "fish", "dash", "ksh", "tcsh", "csh", "nu", "login"},
		strings.TrimPrefix(filepath.Base(f[0]), "-"))
}

// turnOver: the agent isn't working or asking. No hook fires when the user
// dismisses a question with Esc, which leaves Waiting behind for good: after a
// minute the screen decides. Not for agy, whose Waiting also comes from its
// own records.
func turnOver(kind agent.Kind, st state.State, ts time.Time, screen state.State) bool {
	switch st {
	case state.Idle, state.Done:
		return true
	case state.Waiting:
		return kind != agent.KindAntigravity && screen == state.Idle && !ts.IsZero() && time.Since(ts) > time.Minute
	}
	return false
}

// offer types record key into orch if it is free, or leaves it waiting.
func (d deliverer) offer(key, orch string) error {
	v := d.look(orch, "")
	if v.shell {
		return d.mark(key, agent.PendingWaiting, "") // the dashboard still shows it
	}
	// Free twice in a row: right after the user presses Enter the prompt is
	// already empty and the hooks haven't said "thinking" yet.
	settled := d.settled[orch]
	if d.settled[orch] = v.free(); !v.free() {
		delete(d.woken, orch) // the user was at it: normal mode is a new one
	}
	if !v.free() || !settled {
		return nil
	}
	conversation, ok, err := d.dashboardAgrees(key, orch)
	if err != nil || !ok {
		d.settled[orch] = false
		return err
	}
	switch v.box.mode(v.kind, vimOn(v.kind)) {
	case modeUnsure:
		return nil
	case modeNormal:
		if d.woken[orch] { // it didn't work: don't press it again and again
			return nil
		}
		d.woken[orch] = true
		if _, err := mux.typeText(orch, "i"); err != nil {
			return nil
		}
		time.Sleep(keyDelay)
		if n := d.look(orch, conversation); n.pid == v.pid && n.found && n.box.text() == "i" {
			_, _ = mux.typeText(orch, "\x7f") // not in normal mode after all
		}
		return nil // the next look decides
	}
	delete(d.woken, orch)
	if n := d.look(orch, conversation); n.pid != v.pid || !n.free() || n.box.mode(n.kind, vimOn(n.kind)) != modeInsert {
		d.settled[orch] = false // that scan took a while
		return nil
	}
	d.settled[orch] = false
	return d.send(key, orch, v.pid, conversation)
}

// dashboardAgrees scans as the dashboard does, which knows more than the hooks
// and the screen: agy's own records, Claude's background jobs. It also gives the
// orchestrator's conversation id, and drops an out-of-usage report whose worker
// runs again.
func (d deliverer) dashboardAgrees(key, orch string) (conversation string, ok bool, err error) {
	projects, _, _, err := scan(mux, d.stateDir, d.dataDir, true, nil)
	if err != nil {
		return "", false, nil // try again
	}
	for _, p := range projects {
		for _, a := range p.Agents {
			switch a.PaneID {
			case paneOf(key):
				if a.State != state.Thinking && a.OutOfUsage != "" { // still showing the limit
					continue
				}
				recovered := false
				err := agent.UpdateReport(agent.ReportsDir(d.dataDir), key, func(r *agent.Report) *agent.Report {
					if r == nil || !toldOutOfUsage(r) {
						return nil
					}
					recovered = true
					clearReport(r)
					return r
				})
				if err != nil || recovered {
					return "", false, err
				}
			case orch:
				screen := paneState(a.Kind, mux.capture(orch))
				conversation, ok = a.SessionID, turnOver(a.Kind, a.State, a.StateSince, screen)
			}
		}
	}
	return conversation, ok, nil
}

// send types the record's line and submits it. The mark is set first, so a
// crash can lose a report to "unsent" but never type it twice.
func (d deliverer) send(key, orch, pid, conversation string) error {
	exe, err := workflowExecutable()
	if err != nil {
		return err
	}
	text := ""
	err = agent.UpdateReport(agent.ReportsDir(d.dataDir), key, func(r *agent.Report) *agent.Report {
		if r == nil || r.Pending != agent.PendingWaiting {
			return nil
		}
		text = reportLine(exe, *r)
		r.Pending = agent.PendingTyping
		return r
	})
	if err != nil || text == "" {
		return err
	}
	if _, err := mux.typeText(orch, text); errors.Is(err, errNotAgent) {
		return d.mark(key, agent.PendingTyping, agent.PendingWaiting) // nothing was typed
	} else if err != nil {
		return d.mark(key, agent.PendingTyping, agent.PendingUnsent)
	}
	// Claude Code and Codex read an Enter that arrives soon after the typed
	// burst as part of a paste and don't submit. Checked live: Claude Code
	// submits 300ms apart, Codex needs longer (1.5s submits).
	time.Sleep(submitDelay)
	// The user may have typed, or a turn started and asked something: this
	// Enter would send their text, or answer for them.
	if v := d.look(orch, conversation); v.pid != pid || !v.idle || !v.found || v.box.menu() || !v.box.holdsOnly(text) || mux.enter(orch, pid) != nil {
		return d.mark(key, agent.PendingTyping, agent.PendingUnsent)
	}
	if err := d.mark(key, agent.PendingTyping, ""); err != nil {
		return err
	}
	// Hold the shared move.lock briefly after Enter so the CLI's spinner or
	// Thinking hook registers before a waiting orchestrator handoff re-checks it.
	if keyDelay > 0 {
		time.Sleep(keyDelay)
	}
	return nil
}

// reportLine is what the orchestrator reads about a record.
func reportLine(exe string, r agent.Report) string {
	if !toldOutOfUsage(&r) {
		s := fmt.Sprintf("[report] %s %s: %s", r.Window, r.Status, r.Msg)
		// A last word like @file or /name opens a completion menu, which would
		// take the Enter. A space closes it.
		if strings.ContainsAny(s[strings.LastIndex(s, " ")+1:], "@$/#") {
			s += " "
		}
		return s
	}
	// A handed-off record reads "claude→codex": the last one is running.
	// <cli> <model> stay blank: the orchestrator picks one with quota left.
	return fmt.Sprintf(`[report] %s blocked: its CLI (%s) is out of usage: %q. Check its pane, then hand it off: %s handoff %s --cli <cli> --model <model>`,
		r.Window, strings.TrimSpace(lastOf(r.CLI)+" "+lastOf(r.Model)), strings.TrimPrefix(r.Msg, outOfUsage), exe, r.Window)
}
