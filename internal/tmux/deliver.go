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
	"unicode/utf8"

	"github.com/Fenho/agent-monitor-go/internal/agent"
	"github.com/Fenho/agent-monitor-go/internal/state"
)

// Deliver is the only thing that types a report into an orchestrator. A worker's
// record carries the mark (Report.Pending); the line is built from the record at
// delivery, so a report that was replaced or cleared is never typed.

var (
	deliverEvery = 2 * time.Second
	keyDelay     = 300 * time.Millisecond // for a key press to show on screen
	showWait     = time.Minute            // for a typed line to show, and again for Enter to work
	enterEvery   = 5 * time.Second        // between two presses of Enter for one report
	unsentEvery  = time.Minute            // between two looks for an unsent report
)

// maxEnters is how often Enter is pressed for a report just typed: once, and
// three times more if the prompt doesn't let go of it. An unsent one gets a
// single press per look.
const maxEnters = 4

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
	d := newDeliverer(stateDir, dataDir)
	for misses := 0; len(waitingReports(dataDir)) > 0 || d.looking(); time.Sleep(deliverEvery) {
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
	return reportsThat(dataDir, func(r *agent.Report) bool { return r.Pending == agent.PendingWaiting })
}

// typedReports is the keys of the records whose line may be in a prompt.
func typedReports(dataDir string) []string { return reportsThat(dataDir, (*agent.Report).InPrompt) }

func reportsThat(dataDir string, ok func(*agent.Report) bool) []string {
	rs := agent.LoadReports(agent.ReportsDir(dataDir))
	var keys []string
	for k, r := range rs {
		if ok(r) {
			keys = append(keys, k)
		}
	}
	slices.SortFunc(keys, func(a, b string) int {
		return cmp.Or(cmp.Compare(rs[a].PendingAt, rs[b].PendingAt), cmp.Compare(a, b))
	})
	return keys
}

// undelivered: Deliver has work, if only another look for an unsent report.
func undelivered(dataDir string) bool {
	return len(waitingReports(dataDir)) > 0 || len(typedReports(dataDir)) > 0
}

// lockMoveShared acquires a shared non-blocking lock on move.lock so one look
// at an orchestrator, with the keys pressed on it, finishes before a move or
// orchestrator handoff can proceed. It is let go between looks. ok is false when
// a move or handoff holds the exclusive lock.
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
	tries             map[string]*try // record -> its line, typed
}

func newDeliverer(stateDir, dataDir string) deliverer {
	return deliverer{stateDir: stateDir, dataDir: dataDir, settled: map[string]bool{}, woken: map[string]bool{}, lost: map[string]int{}, tries: map[string]*try{}}
}

// try is what Deliver remembers of a line it typed, or found typed.
type try struct {
	until   time.Time // look at every step until then
	next    time.Time // and not again before
	pid     string    // the orchestrator's process it was typed into, if known
	conv    string    // and its conversation, see look
	enters  int
	pressed time.Time // the last Enter
	shown   string    // what the prompt held then
	first   bool      // the look right after typing
}

// mark moves a record from one Pending to another; anything else means the
// record was replaced or cleared meanwhile, and it stays as it is.
func (d deliverer) mark(key, from, to string) error {
	return agent.UpdateReport(agent.ReportsDir(d.dataDir), key, func(r *agent.Report) *agent.Report {
		if r == nil || r.Pending != from {
			return nil
		}
		if from == agent.PendingWaiting || to == agent.PendingWaiting { // it was not typed
			r.Typed, r.Entered = "", ""
		}
		if r.Pending = to; to == agent.PendingUnsent {
			r.PendingAt = time.Now().UnixNano()
		}
		return r
	})
}

// updateTyped changes a record if line is still what was typed for it.
func (d deliverer) updateTyped(key, line string, change func(*agent.Report)) (ok bool, err error) {
	err = agent.UpdateReport(agent.ReportsDir(d.dataDir), key, func(r *agent.Report) *agent.Report {
		if r == nil || !r.InPrompt() || (r.Typed != line && r.Typed != "") {
			return nil
		}
		ok = true
		change(r)
		return r
	})
	return ok, err
}

// looking: a line typed a moment ago is neither in nor given up, or one typed
// before this Deliver started hasn't been looked for.
func (d deliverer) looking() bool {
	return len(reportsThat(d.dataDir, func(r *agent.Report) bool { return r.Pending == agent.PendingTyping })) > 0 ||
		slices.ContainsFunc(typedReports(d.dataDir), func(key string) bool {
			t := d.tries[key]
			return t == nil || time.Now().Before(t.until)
		})
}

// paneOf is the pane id a record's file is named after.
func paneOf(key string) string {
	if mux.Name() == "rex" {
		return key
	}
	return "%" + key
}

// step looks at each orchestrator that has reports, once: first for lines
// already typed, to get them submitted, then to type the oldest one waiting if
// the orchestrator is free. Its errors are about records, not panes.
// Each report acquires a shared move.lock for the duration of its look so
// move/handoff waits at most one look or typing.
func (d deliverer) step() error {
	seen := map[string]bool{}
	each := func(keys []string, one func(string, map[string]bool) error) (bool, error) {
		for _, key := range keys {
			unlock, ok, err := lockMoveShared(d.dataDir)
			if err != nil || !ok {
				return false, err
			}
			err = one(key, seen)
			unlock()
			if err != nil {
				return false, err
			}
		}
		return true, nil
	}
	if ok, err := each(typedReports(d.dataDir), d.finishOne); err != nil || !ok {
		return err
	}
	_, err := each(waitingReports(d.dataDir), d.stepOne)
	return err
}

// orchOf is the orchestrator that record key is for, "" when there is none.
func (d deliverer) orchOf(key string, r *agent.Report) (string, error) {
	skey, _, err := mux.sessionOf(paneOf(key))
	if err != nil || skey == "" { // the worker's pane closed after it reported
		skey = r.SessionKey
	}
	return orchestratorOf(d.dataDir, skey, paneOf(key))
}

func (d deliverer) stepOne(key string, seen map[string]bool) error {
	r := agent.ReadReport(agent.ReportsDir(d.dataDir), key)
	if r == nil {
		return nil
	}
	orch, err := d.orchOf(key, r)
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
	turn  bool // an agent working or asking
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
	v.turn = !v.idle && (st == state.Thinking || st == state.Waiting)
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
					if r == nil || r.Pending != agent.PendingWaiting || !toldOutOfUsage(r) {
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
// crash can lose a report to "unsent" but never type it twice. When the CLI is
// slow, the next steps finish it.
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
		r.Pending, r.Typed, r.Entered = agent.PendingTyping, text, ""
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
	t := &try{pid: pid, conv: conversation, first: true}
	d.tries[key] = t
	// Claude Code and Codex read an Enter that arrives soon after the typed
	// burst as part of a paste and don't submit. Checked live: Claude Code
	// submits 300ms apart, Codex needs longer (1.5s submits).
	time.Sleep(submitDelay)
	t.until = time.Now().Add(showWait)
	_, err = d.finish(key, orch, nil) // the dashboard agreed just before
	t.first = false
	return err
}

// finishOne looks for the line typed for record key. While it may still show,
// nothing else is typed into that orchestrator.
func (d deliverer) finishOne(key string, seen map[string]bool) error {
	r := agent.ReadReport(agent.ReportsDir(d.dataDir), key)
	if r == nil {
		return nil
	}
	t := d.tries[key]
	if t != nil && time.Now().Before(t.next) {
		return nil
	}
	orch, err := d.orchOf(key, r)
	if err == nil && seen[orch] {
		return nil
	}
	if t == nil {
		t = &try{enters: maxEnters - 1} // unsent: one look now, one Enter
		if r.Pending == agent.PendingTyping {
			t.enters, t.until = 0, time.Now().Add(showWait) // its sender died
		}
		d.tries[key] = t
	}
	if err != nil || orch == "" {
		return d.giveUp(key, t)
	}
	held, err := d.finish(key, orch, func() (string, bool, error) { return d.dashboardAgrees(key, orch) })
	if held {
		seen[orch], d.settled[orch] = true, false
	}
	return err
}

// giveUp leaves the line where it is, and looks for it again later.
func (d deliverer) giveUp(key string, t *try) error {
	now := time.Now()
	t.until, t.next, t.enters = now, now.Add(unsentEvery), maxEnters-1
	return d.mark(key, agent.PendingTyping, agent.PendingUnsent)
}

// finish gets the line typed for record key submitted. It presses Enter only
// on a prompt that holds that line and nothing else, never types or erases, and
// clears the mark once the line is gone from the prompt after an Enter.
// agrees, if given, has the last word before Enter: the dashboard's view of
// orch, and its conversation. held is false when nothing more is expected soon.
// ponytail: a CLI that hangs for longer than showWait may get the next report
// too, and shows both as one text: they stay unsent, for the user to send.
// ponytail: between two Enters a CLI that hangs shows an old screen. A word the
// user types right then, unseen, could go with the second one.
func (d deliverer) finish(key, orch string, agrees func() (string, bool, error)) (held bool, err error) {
	r, t := agent.ReadReport(agent.ReportsDir(d.dataDir), key), d.tries[key]
	if r == nil || !r.InPrompt() { // shipped or cleared meanwhile
		delete(d.tries, key)
		return false, nil
	}
	line := r.Typed
	if line == "" { // typed by a version that didn't note it
		exe, err := workflowExecutable()
		if err != nil {
			return false, err
		}
		line = reportLine(exe, *r)
	}
	v := d.look(orch, t.conv)
	if v.shell || (t.pid != "" && v.pid != "" && v.pid != t.pid) { // another process: the line went with the old one
		t.pid = ""
		return false, d.giveUp(key, t)
	}
	if v.submitted(line, r.Entered) {
		return true, d.submitted(key, line)
	}
	now := time.Now()
	if v.idle && v.holds(line, t) {
		if t.enters < maxEnters && now.Sub(t.pressed) >= enterEvery {
			ok := true
			if agrees != nil {
				var conversation string
				if conversation, ok, err = agrees(); err != nil {
					return true, err
				}
				// That scan may have taken a while: the user may have typed, or a
				// turn started and asked something. This Enter would send their
				// text, or answer for them.
				t.conv = cmp.Or(conversation, t.conv)
				n := d.look(orch, t.conv)
				ok = ok && n.pid == v.pid && n.idle && n.holds(line, t)
				v = n
			}
			if ok {
				return true, d.press(key, orch, line, v)
			}
		}
	} else if v.pid != "" && !(v.idle && v.coming(line)) && !(v.turn && !v.found && r.Entered != "") {
		// Something else is there. The card says so at once; the line may still
		// be left alone again.
		if err := d.mark(key, agent.PendingTyping, agent.PendingUnsent); err != nil {
			return true, err
		}
	}
	if !now.Before(t.until) {
		return false, d.giveUp(key, t)
	}
	return true, nil
}

// press submits the line that v shows, and looks whether it went.
func (d deliverer) press(key, orch, line string, v view) error {
	// Noted first: after a crash an empty prompt then means it was submitted.
	before := ""
	ok, err := d.updateTyped(key, line, func(r *agent.Report) {
		before = r.Entered
		r.Typed, r.Entered = line, v.pid
	})
	if err != nil || !ok {
		return err
	}
	t := d.tries[key]
	// Saving waits for the reports lock, and the prompt may have changed by now.
	if n := d.look(orch, t.conv); n.pid != v.pid || !n.idle || !n.holds(line, t) {
		_, err := d.updateTyped(key, line, func(r *agent.Report) { r.Entered = before })
		return err // the next look decides
	}
	t.enters++
	t.pressed, t.shown = time.Now(), v.box.text()
	t.until = t.pressed.Add(showWait)
	if err := mux.enter(orch, v.pid); err != nil {
		return nil // the next look decides
	}
	// Hold the shared move.lock briefly after Enter so the CLI's spinner or
	// Thinking hook registers before a waiting orchestrator handoff re-checks it.
	time.Sleep(keyDelay)
	if d.look(orch, t.conv).submitted(line, v.pid) {
		return d.submitted(key, line)
	}
	return nil
}

// submitted clears the mark of a line that went. A newer report of the same
// worker keeps its own.
func (d deliverer) submitted(key, line string) error {
	delete(d.tries, key)
	_, err := d.updateTyped(key, line, func(r *agent.Report) {
		r.Typed, r.Entered = "", ""
		if r.Pending != agent.PendingWaiting {
			r.Pending = ""
		}
	})
	return err
}

// submitted: Enter was pressed on line in process entered, and the prompt let go
// of it: it is empty, or a turn runs without it. A question that hides the prompt
// says nothing about what is in it.
func (v view) submitted(line, entered string) bool {
	if entered == "" || entered != v.pid || !v.found {
		return false
	}
	return v.box.empty(v.kind) || (v.turn && !v.box.holdsOnly(line) && !strings.Contains(v.box.text(), squash(line)))
}

// coming: the prompt is empty or holds the start of line.
func (v view) coming(line string) bool {
	return v.found && !v.box.menu() && (v.box.empty(v.kind) || strings.HasPrefix(squash(line), v.box.text()))
}

// holds: the prompt holds line and nothing else. A chip doesn't say what is in
// it, so it only counts right after the line was typed, and then only the same
// one again: later it may be a paste of the user's. Codex's says how long the
// text is, which is enough for the minute after typing.
// ponytail: a long report that Claude or agy folds and shows late stays unsent.
func (v view) holds(line string, t *try) bool {
	if !v.found || v.box.menu() || (v.kind == agent.KindAntigravity && strings.Contains(lastLine(v.box.above).String(), "📎")) {
		return false // agy lists files the user attached above the box
	}
	switch text := v.box.text(); {
	case text == squash(line):
		return true
	case t.pid == "" || !time.Now().Before(t.until) || !v.box.holdsOnly(line):
		return false
	case t.shown != "":
		return text == t.shown
	case t.first:
		return true
	default:
		return v.kind == agent.KindCodex && text == fmt.Sprintf("[PastedContent%dchars]", utf8.RuneCountInString(line))
	}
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
