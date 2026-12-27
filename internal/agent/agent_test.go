package agent

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Fenho/agent-monitor-go/internal/state"
)

func TestWorkerColumn(t *testing.T) {
	done, blocked := &Report{Status: StatusDone}, &Report{Status: StatusBlocked}
	for _, c := range []struct {
		s    state.State
		r    *Report
		want int
	}{
		{state.Thinking, nil, ColWorking},
		{state.Thinking, done, ColWorking}, // running overrides a report
		{state.Waiting, done, ColNeedsYou},
		{state.Idle, done, ColReady},
		{state.Done, done, ColReady},
		{state.Idle, blocked, ColNeedsYou},
		{state.Idle, nil, ColNeedsYou},
		{state.Idle, &Report{}, ColNeedsYou}, // dispatched, nothing reported yet
		{state.Done, nil, ColNeedsYou},
		{state.Unknown, nil, ColNeedsYou},
	} {
		if got := WorkerColumn(c.s, c.r); got != c.want {
			t.Errorf("WorkerColumn(%v, %v) = %d, want %d", c.s, c.r, got, c.want)
		}
	}
}

func TestStagesRoundTripAndPrune(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "stages")
	live := PaneIDs([]Project{{Agents: []Agent{{PaneID: "%1"}, {PaneID: "%2"}, {PaneID: "%3"}}}})
	in := map[string]Role{"%1": Orchestrator, "%2": Standing, "%3": Worker, "%9": Orchestrator}
	if err := SaveStages(path, in, live); err != nil {
		t.Fatal(err)
	}
	got := LoadStages(path)
	if len(got) != 2 || got["%1"] != Orchestrator || got["%2"] != Standing {
		t.Fatalf("got %v", got) // %9 is not live, %3 is a worker
	}
	// old stage names are ignored
	_ = os.WriteFile(path, []byte("%1=PLANNING\n%2=REVIEWING\n%3=STANDING\n"), 0o644)
	if got := LoadStages(path); len(got) != 1 || got["%3"] != Standing {
		t.Fatalf("old stages: %v", got)
	}
}

func TestMarkOrchestratorIsUniquePerSession(t *testing.T) {
	path := filepath.Join(t.TempDir(), "stages")
	_ = WriteStages(path, map[string]Role{"%1": Orchestrator, "%7": Orchestrator, "%8": Standing})
	if err := MarkOrchestrator(path, "%2", []string{"%1", "%2", "%3"}); err != nil {
		t.Fatal(err)
	}
	got := LoadStages(path)
	if got["%1"] != Worker || got["%2"] != Orchestrator || got["%7"] != Orchestrator || got["%8"] != Standing {
		t.Fatalf("got %v", got) // %7 is in another session
	}
	if o := OrchestratorOf(got, []string{"%1", "%2", "%3"}); o != "%2" {
		t.Fatalf("orchestrator = %q", o)
	}
	if o := OrchestratorOf(got, []string{"%1", "%3"}); o != "" {
		t.Fatalf("orchestrator = %q, want none", o)
	}
}

func TestReportRoundTrip(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "reports")
	r := Report{Status: StatusDone, TS: time.Unix(1_000_000, 0), Session: "p", Window: "fix", Msg: "line one\nline=two  ",
		Task: "fix", CLI: "agy", Model: "m", Type: "t", Dispatched: 5, Rounds: 3}
	if err := WriteReport(dir, "12", r); err != nil {
		t.Fatal(err)
	}
	r.Msg = "line one line=two"
	if got := ReadReport(dir, "12"); got == nil || *got != r {
		t.Fatalf("got %+v, want %+v", got, r)
	}
	if ReadReport(dir, "99") != nil {
		t.Fatal("missing report should be nil")
	}
	_ = WriteReport(dir, "13", r)
	PruneReports(dir, []string{"%12"})
	if ReadReport(dir, "12") == nil || ReadReport(dir, "13") != nil {
		t.Fatal("prune should keep only live panes")
	}
	if err := RemoveReport(dir, "12"); err != nil || RemoveReport(dir, "12") != nil || ReadReport(dir, "12") != nil {
		t.Fatal("remove")
	}
}

func TestScorecard(t *testing.T) {
	dir := t.TempDir()
	hist := filepath.Join(dir, "scorecard.md")
	t0 := time.Unix(1_000_000, 0)
	at := func(min int) time.Time { return t0.Add(time.Duration(min) * time.Minute) }

	a := Agent{Kind: KindAntigravity, Session: "6 sample", Title: "Fix | tooltip", Branch: "main",
		Report: &Report{Status: StatusDone, TS: at(80)}}
	_ = AppendScorecard(hist, a, Accepted, t0, at(95))
	a.Report = &Report{Status: StatusBlocked, TS: at(80), Task: "t1", CLI: "claude", Model: "haiku", Type: "bugfix", Rounds: 2, Blocked: 1, Waited: 600} // blocked: no ready time; 10m waiting
	_ = AppendScorecard(hist, a, Accepted, t0, at(95))
	data, _ := os.ReadFile(hist)
	s := string(data)
	if strings.Count(s, "| Shipped |") != 1 || !strings.Contains(s, "| 1h20m | 0m | 15m | 1h35m |") ||
		!strings.Contains(s, "| 1h25m | 10m | 0m | 1h35m |") || !strings.Contains(s, `| Fix \| tooltip |  | agy | ? |  | 0 | 0 | accepted | main |`) ||
		!strings.Contains(s, "| t1 | bugfix | claude | haiku |  | 2 | 1 | accepted | main | 1h25m |") {
		t.Errorf("history:\n%s", s)
	}

	// an old-layout table is left alone: a new table starts below it
	old := filepath.Join(dir, "old.md")
	oldTable := "# Agent history\n\n| Shipped | Session | Task | Branch | Planning | Executing | Reviewing | Total |\n|---|---|---|---|---|---|---|---|\n| x | x | x | x | 1m | 1m | 1m | 3m |\n"
	_ = os.WriteFile(old, []byte(oldTable), 0o644)
	_ = AppendScorecard(old, a, Rejected, t0, at(5))
	_ = AppendScorecard(old, a, Rejected, t0, at(5))
	data, _ = os.ReadFile(old)
	s = string(data)
	if !strings.HasPrefix(s, oldTable+"\n| Shipped | Session | Task | Type | CLI | Model | Effort | Rounds | Blocked | Verdict | Branch | Working | Waited | Ready | Total | Planner |\n") || strings.Count(s, "| Working |") != 1 {
		t.Errorf("old history:\n%s", s)
	}
}

func TestScorecardPlanner(t *testing.T) {
	dir := t.TempDir()
	t0 := time.Date(2026, 12, 27, 10, 0, 0, 0, time.Local)
	t1 := t0.Add(30 * time.Minute)

	// Older record on disk without a planner= line reads cleanly with empty Planner.
	oldRec := "status=done\nts=1700000000\nsession=proj\nwindow=legacy\nmsg=ok\ntask=legacy\ncli=claude\nmodel=sonnet\neffort=high\ntype=bug\ndispatched=1700000000\nrounds=1\nblocked=0\nwaited=0\n"
	if err := os.WriteFile(filepath.Join(dir, "42"), []byte(oldRec), 0o644); err != nil {
		t.Fatal(err)
	}
	gotRec := ReadReport(dir, "42")
	if gotRec == nil || gotRec.Task != "legacy" || gotRec.Planner != "" {
		t.Fatalf("older record: %+v", gotRec)
	}

	// Scorecard with the previous 15-column header keeps existing rows byte for byte
	// and starts a new 16-column table below it; AcceptedWork reads both old and new rows.
	card := filepath.Join(dir, "scorecard.md")
	prevHeader := "| Shipped | Session | Task | Type | CLI | Model | Effort | Rounds | Blocked | Verdict | Branch | Working | Waited | Ready | Total |"
	oldContent := "# Agent scorecard\n\n" + prevHeader + "\n" +
		"|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|\n" +
		"| 2026-12-26 09:00 | proj | old-task | backend | claude | sonnet | high | 1 | 0 | accepted | old-br | 20m | 0m | 5m | 25m |\n"
	if err := os.WriteFile(card, []byte(oldContent), 0o644); err != nil {
		t.Fatal(err)
	}

	// New row with planner, row without planner (not guessed), planner's own row (type plan),
	// row with no report, and row with '|' in planner value.
	rows := []struct {
		a       Agent
		verdict string
	}{
		{Agent{Kind: KindCodex, Session: "proj", Branch: "feat-1", Report: &Report{Status: StatusDone, TS: t1, Task: "new-task", CLI: "codex", Model: "gpt-5", Effort: "high", Type: "backend", Planner: "claude-opus-4-6", Rounds: 1}}, Accepted},
		{Agent{Kind: KindClaude, Session: "proj", Branch: "feat-2", Report: &Report{Status: StatusDone, TS: t1, Task: "no-planner", CLI: "claude", Model: "sonnet", Type: "bug", Rounds: 1}}, Accepted},
		{Agent{Kind: KindClaude, Session: "proj", Branch: "main", Report: &Report{Status: StatusDone, TS: t1, Task: "plan-feat", CLI: "claude", Model: "claude-opus-4-6", Type: "plan", Planner: "should-be-empty", Rounds: 1}}, Accepted},
		{Agent{Kind: KindAntigravity, Session: "proj", Title: "ad-hoc", Branch: "main"}, Accepted},
		{Agent{Kind: KindCodex, Session: "proj", Branch: "feat-3", Report: &Report{Status: StatusDone, TS: t1, Task: "pipe-planner", CLI: "codex", Model: "gpt-5", Type: "backend", Planner: "model-a|model-b", Rounds: 1}}, Accepted},
	}
	for _, r := range rows {
		if err := AppendScorecard(card, r.a, r.verdict, t0, t1); err != nil {
			t.Fatal(err)
		}
	}

	raw, err := os.ReadFile(card)
	if err != nil {
		t.Fatal(err)
	}
	s := string(raw)
	if !strings.HasPrefix(s, oldContent+"\n"+scorecardHeader+"\n") {
		t.Fatalf("existing rows were modified or new table missing:\n%s", s)
	}
	if strings.Count(s, scorecardHeader) != 1 {
		t.Fatalf("expected one new table header:\n%s", s)
	}
	for _, want := range []string{
		"| new-task | backend | codex | gpt-5 | high | 1 | 0 | accepted | feat-1 | 30m | 0m | 0m | 30m | claude-opus-4-6 |",
		"| no-planner | bug | claude | sonnet |  | 1 | 0 | accepted | feat-2 | 30m | 0m | 0m | 30m |  |",
		"| plan-feat | plan | claude | claude-opus-4-6 |  | 1 | 0 | accepted | main | 30m | 0m | 0m | 30m |  |",
		"| ad-hoc |  | agy | ? |  | 0 | 0 | accepted | main | 30m | 0m | 0m | 30m |  |",
		`| pipe-planner | backend | codex | gpt-5 |  | 1 | 0 | accepted | feat-3 | 30m | 0m | 0m | 30m | model-a\|model-b |`,
	} {
		if !strings.Contains(s, want) {
			t.Errorf("missing row %q in:\n%s", want, s)
		}
	}

	// AcceptedWork reads both old 15-column and new 16-column accepted rows, skipping type=plan.
	finishes := AcceptedWork(card)["proj"]
	var gotTasks []string
	for _, f := range finishes {
		gotTasks = append(gotTasks, f.What)
	}
	wantTasks := []string{"old-task", "new-task", "no-planner", "ad-hoc", "pipe-planner"}
	if strings.Join(gotTasks, ",") != strings.Join(wantTasks, ",") {
		t.Fatalf("AcceptedWork tasks = %v, want %v", gotTasks, wantTasks)
	}
}

func TestStartedAndForget(t *testing.T) {
	journal := filepath.Join(t.TempDir(), "stage-events")
	t0 := time.Unix(1_000_000, 0)
	_ = LogStage(journal, "%1", Orchestrator, t0.Add(5*time.Minute))
	_ = LogStage(journal, "%2", Worker, t0)
	if got := Started(journal, "%1", t0.Add(time.Hour)); !got.Equal(t0.Add(5 * time.Minute)) {
		t.Errorf("journal older than process: %v", got)
	}
	if got := Started(journal, "%1", t0); !got.Equal(t0) {
		t.Errorf("process older than journal: %v", got)
	}
	if err := ForgetPane(journal, "%1"); err != nil {
		t.Fatal(err)
	}
	if got := Started(journal, "%1", t0.Add(time.Hour)); !got.Equal(t0.Add(time.Hour)) {
		t.Errorf("after forget: %v", got)
	}
}

func TestRemapKeepsStartAcrossRestore(t *testing.T) {
	dir := t.TempDir()
	stages, journal, reports := filepath.Join(dir, "stages"), filepath.Join(dir, "stage-events"), filepath.Join(dir, "reports")
	t0 := time.Unix(1_000_000, 0)

	// before the crash: %5 started at t0 and is the orchestrator; %7 is unrelated
	_ = LogStage(journal, "%5", Orchestrator, t0)
	_ = LogStage(journal, "%7", Standing, t0.Add(time.Minute))
	_ = WriteStages(stages, map[string]Role{"%5": Orchestrator, "%7": Standing})
	_ = WriteReport(reports, "5", Report{Status: StatusDone, Msg: "five"})
	_ = WriteReport(reports, "7", Report{Status: StatusDone, Msg: "seven"})
	_ = WriteReport(reports, "2", Report{Status: StatusBlocked, Msg: "was %2, now someone else"})

	// restore: %5 came back as %2; %7 wasn't saved. Re-keying must not collide
	// with the old report of %2.
	if err := RemapPanes(stages, journal, reports, map[string]string{"%5": "%2"}); err != nil {
		t.Fatal(err)
	}
	if got := LoadStages(stages); len(got) != 1 || got["%2"] != Orchestrator {
		t.Fatalf("stages = %v", got)
	}
	if got := Started(journal, "%2", t0.Add(time.Hour)); !got.Equal(t0) {
		t.Fatalf("start = %v", got)
	}
	if es := events(journal, "%7"); len(es) != 0 {
		t.Fatalf("unsaved pane kept: %v", es)
	}
	if r := ReadReport(reports, "2"); r == nil || r.Msg != "five" || ReadReport(reports, "5") != nil || ReadReport(reports, "7") != nil {
		t.Fatalf("reports not re-keyed: %+v", r)
	}
}

func TestScorecardEffort(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sc.md")
	t0 := time.Unix(1_000_000, 0)
	a := Agent{Kind: KindClaude, Session: "s", Branch: "b",
		Report: &Report{Status: StatusDone, TS: t0, Task: "t", CLI: "claude", Model: "sonnet", Effort: "medium→high", Rounds: 2}}
	_ = AppendScorecard(path, a, Accepted, t0, t0.Add(time.Hour))
	a.Report = &Report{Task: "u", CLI: "agy", Model: "m"} // no effort: the CLI's default
	_ = AppendScorecard(path, a, Accepted, t0, t0.Add(time.Hour))
	data, _ := os.ReadFile(path)
	s := string(data)
	if !strings.Contains(s, "| CLI | Model | Effort | Rounds |") ||
		!strings.Contains(s, "| t |  | claude | sonnet | medium→high | 2 |") ||
		!strings.Contains(s, "| u |  | agy | m |  | 0 |") {
		t.Errorf("scorecard:\n%s", s)
	}
	r := Report{Task: "t", Effort: "medium→high"}
	dir := t.TempDir()
	_ = WriteReport(dir, "1", r)
	if got := ReadReport(dir, "1"); got == nil || got.Effort != "medium→high" {
		t.Errorf("report effort round trip: %+v", got)
	}
}

func TestSetKVConcurrentWritersKeepEveryLine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "codex-sessions")
	done := make(chan error)
	for i := range 20 {
		go func() { done <- SetKV(path, "block:"+strconv.Itoa(i), "v") }()
	}
	for range 20 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	if n := len(ReadKV(path)); n != 20 {
		t.Errorf("%d of 20 lines kept", n)
	}
}

func TestMovePane(t *testing.T) {
	data, states := t.TempDir(), t.TempDir()
	_ = WriteStages(filepath.Join(data, "stages"), map[string]Role{"block:a": Standing})
	_ = LogStage(filepath.Join(data, "stage-events"), "block:a", Worker, time.Unix(100, 0))
	_ = WriteReport(ReportsDir(data), "block:a", Report{Task: "t"})
	_ = SetKV(filepath.Join(data, "codex-sessions"), "block:a", "1 thr")
	_ = os.WriteFile(filepath.Join(states, "block:a"), []byte("state=done\n"), 0o644)
	_ = os.WriteFile(filepath.Join(states, "block:b"), []byte("state=thinking\n"), 0o644) // the new CLI's own
	if err := MovePane(data, data, states, "block:a", "block:b"); err != nil {
		t.Fatal(err)
	}
	if LoadStages(filepath.Join(data, "stages"))["block:b"] != Standing || ReadReport(ReportsDir(data), "block:b") == nil ||
		Started(filepath.Join(data, "stage-events"), "block:b", time.Now()).Unix() != 100 || ReadKV(filepath.Join(data, "codex-sessions"))["block:b"] != "1 thr" {
		t.Error("not all records moved")
	}
	if b, _ := os.ReadFile(filepath.Join(states, "block:b")); string(b) != "state=thinking\n" {
		t.Errorf("new CLI's state overwritten: %q", b)
	}
	if ReadReport(ReportsDir(data), "block:a") != nil || len(ReadKV(filepath.Join(data, "codex-sessions"))) != 1 {
		t.Error("old records left")
	}
}

// Across data dirs (a move from tmux to Rex) only old's records leave src.
func TestMovePaneAcrossDirs(t *testing.T) {
	src, dst, states := t.TempDir(), t.TempDir(), t.TempDir()
	_ = WriteStages(filepath.Join(src, "stages"), map[string]Role{"%1": Orchestrator, "%2": Standing})
	_ = WriteStages(filepath.Join(dst, "stages"), map[string]Role{"block:x": Orchestrator})
	_ = LogStage(filepath.Join(src, "stage-events"), "%1", Orchestrator, time.Unix(100, 0))
	_ = LogStage(filepath.Join(src, "stage-events"), "%2", Standing, time.Unix(200, 0))
	_ = WriteReport(ReportsDir(src), "1", Report{Task: "t"})
	_ = WriteReport(ReportsDir(src), "2", Report{Task: "u"})
	if err := MovePane(src, dst, states, "%1", "block:b"); err != nil {
		t.Fatal(err)
	}
	if got := LoadStages(filepath.Join(dst, "stages")); got["block:b"] != Orchestrator || got["block:x"] != Orchestrator {
		t.Errorf("dst roles = %v", got)
	}
	if got := LoadStages(filepath.Join(src, "stages")); len(got) != 1 || got["%2"] != Standing {
		t.Errorf("src roles = %v", got)
	}
	if Started(filepath.Join(dst, "stage-events"), "block:b", time.Now()).Unix() != 100 ||
		len(events(filepath.Join(src, "stage-events"), "%1")) != 0 || len(events(filepath.Join(src, "stage-events"), "%2")) != 1 {
		t.Error("journal lines not moved")
	}
	if ReadReport(ReportsDir(dst), "block:b") == nil || ReadReport(ReportsDir(src), "1") != nil || ReadReport(ReportsDir(src), "2") == nil {
		t.Error("reports not moved")
	}
}
