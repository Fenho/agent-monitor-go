// Package agent defines the domain types: agents (one per feature/fix) grouped
// into projects (one per tmux session), each agent an orchestrator, a worker or standing.
package agent

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Fenho/agent-monitor-go/internal/state"
)

// Role is what an agent is for in its project. Workers (the zero value) have
// no entry in the stages file; their column is derived, see WorkerColumn.
type Role int

const (
	Worker       Role = iota // does one task; reports back to the orchestrator
	Orchestrator             // the one agent per project the user talks to
	Standing                 // always-on agent (e.g. a trainer): its own row
)

func (r Role) String() string {
	switch r {
	case Orchestrator:
		return "ORCHESTRATOR"
	case Standing:
		return "STANDING"
	}
	return "WORKER"
}

// Columns is the left-to-right board layout.
var Columns = []string{"ORCHESTRATOR", "WORKING", "NEEDS YOU", "READY"}

const (
	ColOrchestrator = iota
	ColWorking
	ColNeedsYou
	ColReady
)

// WorkerColumn is where a worker's card shows. A running agent beats any
// report; otherwise only a `done` report means ready. A `blocked` report, and
// a worker that stopped without reporting, both wait on a human.
// ponytail: a worker resumed with fixes that stops without reporting again
// still shows its old `done`.
func WorkerColumn(s state.State, r *Report) int {
	switch {
	case s == state.Thinking:
		return ColWorking
	case s == state.Waiting:
		return ColNeedsYou
	case r != nil && r.Status == StatusDone:
		return ColReady
	}
	return ColNeedsYou
}

// Kind identifies which CLI backs an agent.
type Kind string

const (
	KindClaude      Kind = "claude"
	KindAntigravity Kind = "antigravity"
	KindGemini      Kind = "gemini"
	KindCodex       Kind = "codex"
)

// Badge returns a subtle marker for non-Claude agents (empty for Claude/unset).
func (k Kind) Badge() string {
	switch k {
	case KindAntigravity, KindGemini, KindCodex:
		return "•"
	default:
		return ""
	}
}

// Agent is a coding session running in a tmux pane or in Claude's background.
type Agent struct {
	Kind        Kind   // which CLI backs this agent
	JobID       string `json:",omitempty"` // short Claude job ID for attach
	Background  bool   `json:",omitempty"`
	PaneID      string // tmux pane id or Rex block id, empty for a detached session
	SessionID   string // agent conversation/session id, may be empty
	Session     string // session name, as shown
	SessionKey  string // what names the session to the multiplexer: tmux session name, Rex session id
	WindowIndex string
	WindowName  string
	PaneIndex   string
	Label       string // window name, plus ".<pane index>" when the window has several agents
	Path        string // pane current path
	Branch      string // git branch at Path, if any
	PID         string
	Title       string // conversation title, e.g. "Fix tooltip"
	AgentPID    string // the agent process, for its start time
	Effort      string `json:",omitempty"` // reasoning effort, e.g. "high"; "" if unknown

	State      state.State
	StateSince time.Time
	LastChange time.Time `json:"-"`          // hook evidence retained when the board hides idle timers
	Report     *Report   `json:",omitempty"` // latest worker report, if any
	OutOfUsage string    `json:",omitempty"` // a worker's usage-limit message, while on screen
}

// Project is all agents in one session: one board row. A FREE session is a
// Project without agents.
type Project struct {
	Session    string
	SessionKey string
	Agents     []Agent
	// Reports not yet submitted to the session's orchestrator.
	ReportsWaiting, ReportsUnsent int
}

// PaneIDs lists the panes of the projects' agents.
func PaneIDs(projects []Project) []string {
	var ids []string
	for _, p := range projects {
		for _, a := range p.Agents {
			if a.PaneID != "" {
				ids = append(ids, a.PaneID)
			}
		}
	}
	return ids
}

// Roles persist as "<pane id>=<ROLE>" lines. Only orchestrators and standing
// agents are stored; a missing entry means Worker. Old PLANNING/REVIEWING
// lines don't parse and drop out on the next save.
// ponytail: keyed by pane id, which tmux reuses after a server restart; key by
// Claude session id once hooks exist.

// LoadStages reads the saved roles; a missing file is an empty map.
func LoadStages(path string) map[string]Role {
	m := map[string]Role{}
	data, _ := os.ReadFile(path)
	for _, line := range strings.Split(string(data), "\n") {
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		for _, r := range []Role{Orchestrator, Standing} {
			if r.String() == v {
				m[k] = r
			}
		}
	}
	return m
}

// WriteStages replaces the stages file with the non-worker roles in m.
func WriteStages(path string, m map[string]Role) error {
	var b strings.Builder
	for _, k := range slices.Sorted(maps.Keys(m)) {
		if m[k] != Worker {
			b.WriteString(k + "=" + m[k].String() + "\n")
		}
	}
	return writeFile(path, b.String())
}

// MarkOrchestrator makes pane its session's only orchestrator; sessionPanes
// are all panes of that session.
func MarkOrchestrator(path, pane string, sessionPanes []string) error {
	m := LoadStages(path)
	for _, p := range sessionPanes {
		if m[p] == Orchestrator {
			delete(m, p)
		}
	}
	m[pane] = Orchestrator
	return WriteStages(path, m)
}

// OrchestratorOf is the orchestrator among sessionPanes, or "".
func OrchestratorOf(m map[string]Role, sessionPanes []string) string {
	for _, p := range sessionPanes {
		if m[p] == Orchestrator {
			return p
		}
	}
	return ""
}

// The journal records every role change as "<unix> <pane id> <ROLE>" lines;
// its oldest line per pane backdates a task's start (see Started).
// ponytail: lines of panes that die without shipping are never pruned; the
// file grows a line per change.

// LogStage appends a role change to the journal.
func LogStage(path, pane string, r Role, t time.Time) error {
	return appendFile(path, fmt.Sprintf("%d %s %s\n", t.Unix(), pane, r))
}

// events is a pane's journal times, oldest first.
func events(path, pane string) []time.Time {
	var es []time.Time
	data, _ := os.ReadFile(path)
	for _, line := range strings.Split(string(data), "\n") {
		f := strings.Fields(line)
		if len(f) != 3 || f[1] != pane {
			continue
		}
		if sec, err := strconv.ParseInt(f[0], 10, 64); err == nil {
			es = append(es, time.Unix(sec, 0))
		}
	}
	slices.SortFunc(es, func(a, b time.Time) int { return a.Compare(b) })
	return es
}

// Started is when a pane's task began: its agent's process start, or its
// first journal entry if older (an agent resumed after a crash keeps the time
// it had logged before).
// ponytail: trusts every journal line for the pane id. Restore re-keys the
// journal to the new pane ids and drops the rest; a tmux restart without
// restore could leave an old agent's lines on a reused id.
func Started(path, pane string, procStart time.Time) time.Time {
	if es := events(path, pane); len(es) > 0 && es[0].Before(procStart) {
		return es[0]
	}
	return procStart
}

// RemapPanes re-keys the stages file, the journal and the report files after
// tmux handed out new pane ids (old -> new). Entries of panes not in ids are
// dropped: their ids may now belong to unrelated panes.
func RemapPanes(stagesPath, journalPath, reportsDir string, ids map[string]string) error {
	roles := LoadStages(stagesPath)
	for old, r := range roles {
		delete(roles, old)
		if nu, ok := ids[old]; ok {
			roles[nu] = r
		}
	}
	if err := WriteStages(stagesPath, roles); err != nil {
		return err
	}
	var b strings.Builder
	data, _ := os.ReadFile(journalPath)
	for _, line := range strings.Split(string(data), "\n") {
		if f := strings.Fields(line); len(f) == 3 {
			if nu, ok := ids[f[1]]; ok {
				b.WriteString(f[0] + " " + nu + " " + f[2] + "\n")
			}
		}
	}
	if err := writeFile(journalPath, b.String()); err != nil {
		return err
	}
	return remapReports(reportsDir, ids)
}

// writeFile replaces path atomically, so a crash mid-write can't truncate it.
func writeFile(path, data string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*.tmp") // own name: writers may race
	if err != nil {
		return err
	}
	_, err = f.WriteString(data)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(f.Name(), 0o644)
	}
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		_ = os.Remove(f.Name())
	}
	return err
}

// ForgetPane drops a pane's journal lines, so a later agent reusing the pane
// id starts clean.
func ForgetPane(path, pane string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil // no journal: nothing to forget
	}
	var keep []string
	for _, line := range strings.Split(strings.TrimRight(string(data), "\n"), "\n") {
		if f := strings.Fields(line); len(f) == 3 && f[1] == pane {
			continue
		}
		keep = append(keep, line)
	}
	out := strings.Join(keep, "\n")
	if out != "" {
		out += "\n"
	}
	return os.WriteFile(path, []byte(out), 0o644)
}

const scorecardHeader = "| Shipped | Session | Task | Type | CLI | Model | Effort | Rounds | Blocked | Verdict | Branch | Working | Waited | Ready | Total | Planner |"

// Verdicts the user gives when shipping.
const (
	Accepted = "accepted"
	Rejected = "rejected"
)

// AppendScorecard adds a shipped task as a row of the markdown table at path,
// so the orchestrator can later route task types to the CLI/model that does
// them best. Total runs from start to shipped; Ready is the time since a `done`
// report. A missing file gets the header; a file with an older table layout
// gets a new table below it instead of mixed-up columns.
func AppendScorecard(path string, a Agent, verdict string, start, shipped time.Time) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	var b strings.Builder
	hdr := scorecardHeader + "\n|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|\n"
	switch data, err := os.ReadFile(path); {
	case os.IsNotExist(err):
		b.WriteString("# Agent scorecard\n\n" + hdr)
	case !strings.Contains(string(data), scorecardHeader):
		b.WriteString("\n" + hdr)
	}
	total := shipped.Sub(start)
	var ready time.Duration
	if a.Report != nil && a.Report.Status == StatusDone {
		ready = min(shipped.Sub(a.Report.TS), total)
	}
	var waited time.Duration
	task, cli, model, effort, typ, planner, rounds, blocked := a.Title, string(a.Kind), "?", "", "", "", 0, 0
	if cli == string(KindAntigravity) {
		cli = "agy"
	}
	if r := a.Report; r != nil {
		rounds, blocked = r.Rounds, r.Blocked
		if r.Task != "" {
			task = r.Task
		}
		if r.CLI != "" {
			cli = r.CLI
		}
		if r.Model != "" {
			model = r.Model
		}
		effort, typ = r.Effort, r.Type
		if typ != "plan" {
			planner = r.Planner
		}
		waited = min(time.Duration(r.Waited)*time.Second, total-ready)
	}
	cell := func(s string) string { return strings.ReplaceAll(s, "|", "\\|") }
	fmt.Fprintf(&b, "| %s | %s | %s | %s | %s | %s | %s | %d | %d | %s | %s | %s | %s | %s | %s | %s |\n",
		shipped.Format("2006-01-02 15:04"), cell(a.Session), cell(task), cell(typ), cell(cli), cell(model), cell(effort),
		rounds, blocked, verdict, cell(a.Branch), Dur(total-ready-waited), Dur(waited), Dur(ready), Dur(total), cell(planner))
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.WriteString(b.String()); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// Dur formats a duration to the minute: "2h05m", "12m", "0m".
func Dur(d time.Duration) string {
	m := int(d.Round(time.Minute).Minutes())
	if m < 60 {
		return fmt.Sprintf("%dm", m)
	}
	return fmt.Sprintf("%dh%02dm", m/60, m%60)
}

// SaveStages writes the roles for the given live panes, dropping dead ones.
func SaveStages(path string, roles map[string]Role, live []string) error {
	keep := map[string]Role{}
	for _, id := range live {
		keep[id] = roles[id]
	}
	return WriteStages(path, keep)
}

// MovePane re-keys what is kept about pane old to pane nu, for a Rex worker
// restarted in a new block: its role, journal lines, report, state file
// (stateDir/<key>) and codex-session line. The rest is left alone. srcDir and
// dstDir are the data dirs old and nu belong to: the same one for a restart,
// tmux's and Rex's for a move.
func MovePane(srcDir, dstDir, stateDir, old, nu string) error {
	roles, dstRoles := LoadStages(filepath.Join(srcDir, "stages")), LoadStages(filepath.Join(dstDir, "stages"))
	if srcDir == dstDir {
		dstRoles = roles
	}
	if r, ok := roles[old]; ok {
		delete(roles, old)
		dstRoles[nu] = r
		if err := WriteStages(filepath.Join(dstDir, "stages"), dstRoles); err != nil {
			return err
		}
		if srcDir != dstDir {
			if err := WriteStages(filepath.Join(srcDir, "stages"), roles); err != nil {
				return err
			}
		}
	}
	journal := filepath.Join(srcDir, "stage-events")
	if data, err := os.ReadFile(journal); err == nil {
		var keep, moved strings.Builder
		for _, line := range strings.Split(string(data), "\n") {
			if f := strings.Fields(line); len(f) == 3 {
				if f[1] == old {
					f[1] = nu
					if srcDir != dstDir {
						moved.WriteString(strings.Join(f, " ") + "\n")
						continue
					}
				}
				keep.WriteString(strings.Join(f, " ") + "\n")
			}
		}
		if moved.Len() > 0 {
			if err := appendFile(filepath.Join(dstDir, "stage-events"), moved.String()); err != nil {
				return err
			}
		}
		if err := writeFile(journal, keep.String()); err != nil {
			return err
		}
	}
	unlock, err := lockReports(ReportsDir(srcDir))
	if err != nil {
		return err
	}
	defer unlock()
	ok, nk := strings.TrimPrefix(old, "%"), strings.TrimPrefix(nu, "%")
	for _, d := range [][2]string{{ReportsDir(srcDir), ReportsDir(dstDir)}, {stateDir, stateDir}} {
		if d[0] == "" {
			continue
		}
		dst := filepath.Join(d[1], nk)
		if _, err := os.Stat(dst); err == nil && d[0] == stateDir {
			_ = os.Remove(filepath.Join(d[0], ok)) // the new CLI's hooks already wrote its own
			continue
		}
		if err := os.MkdirAll(d[1], 0o755); err != nil {
			return err
		}
		if err := os.Rename(filepath.Join(d[0], ok), dst); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	codex := filepath.Join(srcDir, "codex-sessions")
	if v, found := ReadKV(codex)[old]; found {
		if err := SetKV(filepath.Join(dstDir, "codex-sessions"), nu, v); err != nil {
			return err
		}
		return SetKV(codex, old, "")
	}
	return nil
}

// appendFile adds data to the end of path.
func appendFile(path, data string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.WriteString(data); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// ReadKV reads a file of "<key>\t<value>" lines, as Rex keeps per-block values.
func ReadKV(path string) map[string]string {
	m := map[string]string{}
	data, _ := os.ReadFile(path)
	for _, line := range strings.Split(string(data), "\n") {
		if k, v, ok := strings.Cut(line, "\t"); ok {
			m[k] = v
		}
	}
	return m
}

// SetKV sets key's value in a ReadKV file; an empty value removes it. A lock
// file keeps hooks of panes starting together from losing each other's lines.
// ponytail: lines of closed blocks are never pruned; one line per block ever used.
func SetKV(path, key, val string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	lock, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return err
	}
	defer lock.Close() // closing drops the lock
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	m := ReadKV(path)
	if val == "" {
		delete(m, key)
	} else {
		m[key] = val
	}
	var b strings.Builder
	for _, k := range slices.Sorted(maps.Keys(m)) {
		b.WriteString(k + "\t" + m[k] + "\n")
	}
	return writeFile(path, b.String())
}
