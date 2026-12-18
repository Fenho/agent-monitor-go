package agent

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Report statuses a worker can file.
const (
	StatusDone    = "done"
	StatusBlocked = "blocked"
)

// Report is a worker's record: how dispatch launched it plus its latest word
// to its orchestrator, kept in $DATA_DIR/reports/<pane id without %> as
// key=value lines. The scorecard row is built from it on ship.
type Report struct {
	Status  string // StatusDone or StatusBlocked; empty until the first report
	TS      time.Time
	Session string
	Window  string
	Msg     string // one line

	Task       string // dispatch name
	CLI        string // claude, agy or codex
	Model      string // may be empty
	Effort     string // may be empty: the CLI's default
	Type       string // task type, may be empty
	Dir        string // canonical path of the directory the worker owns; empty on older records
	Dispatched int64  // unix seconds
	Rounds     int    // `done` reports so far
	Blocked    int    // `blocked` reports so far: times it needed the user to get unstuck
	Waited     int64  // seconds spent waiting on the user before the first done report (from hooks)
}

// ReportsDir is where a data dir keeps its report files.
func ReportsDir(dataDir string) string { return filepath.Join(dataDir, "reports") }

// WriteReport saves the report of a pane (key: its id without "%").
func WriteReport(dir, key string, r Report) error {
	msg := strings.Join(strings.Fields(r.Msg), " ") // one line
	var ts int64                                    // a zero time.Time would write a huge negative
	if !r.TS.IsZero() {
		ts = r.TS.Unix()
	}
	one := func(s string) string { return strings.Join(strings.Fields(s), " ") }
	wdir := r.Dir
	if strings.ContainsAny(wdir, "\r\n") { // a line break would corrupt the record; no dir means never cleaned up
		wdir = ""
	}
	return writeFile(filepath.Join(dir, key), "status="+r.Status+"\nts="+strconv.FormatInt(ts, 10)+
		"\nsession="+r.Session+"\nwindow="+r.Window+"\nmsg="+msg+
		"\ntask="+one(r.Task)+"\ncli="+r.CLI+"\nmodel="+r.Model+"\neffort="+r.Effort+"\ntype="+r.Type+"\ndir="+wdir+
		"\ndispatched="+strconv.FormatInt(r.Dispatched, 10)+"\nrounds="+strconv.Itoa(r.Rounds)+"\nblocked="+strconv.Itoa(r.Blocked)+"\nwaited="+strconv.FormatInt(r.Waited, 10)+"\n")
}

// ReadReport loads a pane's report, or nil if it has none.
func ReadReport(dir, key string) *Report {
	data, err := os.ReadFile(filepath.Join(dir, key))
	if err != nil {
		return nil
	}
	r := &Report{}
	for _, line := range strings.Split(string(data), "\n") {
		k, v, _ := strings.Cut(line, "=")
		switch k {
		case "status":
			r.Status = v
		case "ts":
			sec, _ := strconv.ParseInt(v, 10, 64)
			r.TS = time.Unix(sec, 0)
		case "session":
			r.Session = v
		case "window":
			r.Window = v
		case "msg":
			r.Msg = v
		case "task":
			r.Task = v
		case "cli":
			r.CLI = v
		case "model":
			r.Model = v
		case "effort":
			r.Effort = v
		case "type":
			r.Type = v
		case "dir":
			r.Dir = v
		case "dispatched":
			r.Dispatched, _ = strconv.ParseInt(v, 10, 64)
		case "rounds":
			r.Rounds, _ = strconv.Atoi(v)
		case "blocked":
			r.Blocked, _ = strconv.Atoi(v)
		case "waited":
			r.Waited, _ = strconv.ParseInt(v, 10, 64)
		}
	}
	return r
}

// RemoveReport deletes a pane's report; a missing one is fine.
func RemoveReport(dir, key string) error {
	if err := os.Remove(filepath.Join(dir, key)); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// PruneReports deletes the reports of panes that are not live.
// ponytail: runs on each successful refresh that finds agents; a refresh
// before `restore` has re-keyed the reports after a crash would drop them.
func PruneReports(dir string, live []Project) {
	keep := map[string]bool{}
	for _, p := range live {
		for _, a := range p.Agents {
			keep[strings.TrimPrefix(a.PaneID, "%")] = true
		}
	}
	es, _ := os.ReadDir(dir)
	for _, e := range es {
		if !keep[e.Name()] {
			_ = os.Remove(filepath.Join(dir, e.Name()))
		}
	}
}

// remapReports re-keys report files old pane id -> new, dropping unmapped ones.
func remapReports(dir string, ids map[string]string) error {
	es, _ := os.ReadDir(dir)
	moved := map[string][]byte{}
	for _, e := range es {
		p := filepath.Join(dir, e.Name())
		if nu, ok := ids["%"+e.Name()]; ok {
			moved[strings.TrimPrefix(nu, "%")], _ = os.ReadFile(p)
		}
		if err := os.Remove(p); err != nil {
			return err
		}
	}
	for k, data := range moved {
		if err := writeFile(filepath.Join(dir, k), string(data)); err != nil {
			return err
		}
	}
	return nil
}
