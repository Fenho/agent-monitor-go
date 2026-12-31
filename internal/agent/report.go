package agent

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Report statuses a worker can file.
const (
	StatusDone    = "done"
	StatusBlocked = "blocked"
)

// Where a report is on its way to the orchestrator's prompt (Report.Pending);
// empty means delivered, or nothing to deliver.
const (
	PendingWaiting = "waiting" // held until the orchestrator is idle with an empty prompt
	PendingTyping  = "typing"  // being typed: found after a crash, it is never typed again
	PendingUnsent  = "unsent"  // typed, or maybe typed, but not submitted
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

	SessionKey string // the session it reported from (tmux: its name; Rex: its id)
	Pending    string // see PendingWaiting
	PendingAt  int64  // unix nanoseconds: the order reports are delivered in; once unsent, since when
	Typed      string // the line put in the orchestrator's prompt, until it is known to be submitted
	Entered    string // the orchestrator's process Enter was pressed in for Typed, if it was

	Task       string // dispatch name
	CLI        string // claude, agy or codex
	Model      string // may be empty
	Effort     string // may be empty: the CLI's default
	Type       string // task type, may be empty
	Planner    string // model that wrote the plan, may be empty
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
		"\nsession_key="+r.SessionKey+"\npending="+r.Pending+"\npending_at="+strconv.FormatInt(r.PendingAt, 10)+
		"\ntyped="+strings.NewReplacer("\r", " ", "\n", " ").Replace(r.Typed)+"\nentered="+r.Entered+
		"\ntask="+one(r.Task)+"\ncli="+r.CLI+"\nmodel="+r.Model+"\neffort="+r.Effort+"\ntype="+r.Type+"\nplanner="+one(r.Planner)+"\ndir="+wdir+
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
		case "session_key":
			r.SessionKey = v
		case "pending":
			r.Pending = v
		case "pending_at":
			r.PendingAt, _ = strconv.ParseInt(v, 10, 64)
		case "typed":
			r.Typed = v
		case "entered":
			r.Entered = v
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
		case "planner":
			r.Planner = v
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

// lockReports keeps two processes from changing a record at the same time: a
// mark written back from an old read would deliver a report twice, or never.
// The lock file sits next to dir, whose files are all records.
func lockReports(dir string) (unlock func(), err error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(dir+".lock", os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		f.Close()
		return nil, err
	}
	return func() { f.Close() }, nil // closing drops the lock
}

// UpdateReport changes a pane's report in place: change gets the record as it
// is now, or nil if there is none, and returns what to save, or nil for no change.
func UpdateReport(dir, key string, change func(*Report) *Report) error {
	unlock, err := lockReports(dir)
	if err != nil {
		return err
	}
	defer unlock()
	if r := change(ReadReport(dir, key)); r != nil {
		return WriteReport(dir, key, *r)
	}
	return nil
}

// LoadReports is every record in dir, by key.
func LoadReports(dir string) map[string]*Report {
	m := map[string]*Report{}
	es, _ := os.ReadDir(dir)
	for _, e := range es {
		if strings.HasSuffix(e.Name(), ".tmp") { // being written
			continue
		}
		if r := ReadReport(dir, e.Name()); r != nil {
			m[e.Name()] = r
		}
	}
	return m
}

// RemoveReport deletes a pane's report; a missing one is fine.
func RemoveReport(dir, key string) error {
	unlock, err := lockReports(dir)
	if err != nil {
		return err
	}
	defer unlock()
	if err := os.Remove(filepath.Join(dir, key)); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// unsentKept is how long the card of an orchestrator mentions an unsent report
// whose worker is gone, so can't be shipped, and how long Deliver looks for it.
const unsentKept = 24 * time.Hour

// InPrompt: r's line may still sit in the orchestrator's prompt. That includes
// the line of a report its worker has since replaced with a newer one.
func (r *Report) InPrompt() bool {
	switch r.Pending {
	case PendingTyping:
		return true
	case PendingWaiting:
		return r.Typed != ""
	case PendingUnsent:
		return time.Since(time.Unix(0, r.PendingAt)) <= unsentKept
	}
	return false
}

// PruneReports deletes the reports of panes that are not live, except one the
// orchestrator hasn't got: its worker may quit before it is delivered.
// ponytail: runs on each successful refresh that finds agents; a refresh
// before `restore` has re-keyed the reports after a crash would drop them.
func PruneReports(dir string, live []string) {
	keep := map[string]bool{}
	for _, id := range live {
		keep[strings.TrimPrefix(id, "%")] = true
	}
	unlock, err := lockReports(dir)
	if err != nil {
		return
	}
	defer unlock()
	es, _ := os.ReadDir(dir)
	for _, e := range es {
		if keep[e.Name()] {
			continue
		}
		if r := ReadReport(dir, e.Name()); r == nil || r.Pending == "" ||
			(r.Pending == PendingUnsent && !r.InPrompt()) {
			_ = os.Remove(filepath.Join(dir, e.Name()))
		}
	}
}

// remapReports re-keys report files old pane id -> new, dropping unmapped ones.
func remapReports(dir string, ids map[string]string) error {
	unlock, err := lockReports(dir)
	if err != nil {
		return err
	}
	defer unlock()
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
