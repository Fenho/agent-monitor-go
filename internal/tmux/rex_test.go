package tmux

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Fenho/agent-monitor-go/internal/agent"
	"github.com/Fenho/agent-monitor-go/internal/state"
)

// Rex is tested against a fake rex that answers with JSON recorded from Rex
// 1.0.1 (testdata/rex): a session "proj" with Claude in its first window and
// Codex in window "cx".
const (
	rexSess   = "session:22222222-2222-7333-8444-555555555555"
	rexClaude = "block:33333333-2222-7333-8444-555555555555"
	rexCodex  = "block:44444444-2222-7333-8444-555555555555"
)

func newRexFake(t *testing.T, from, client string) (*fake, string) {
	f := newFake(t)
	data := t.TempDir()
	td, _ := filepath.Abs("testdata/rex")
	r := "--autostart=false "
	f.on("rex",
		r+"ls", "@"+td+"/ls.json",
		r+"session inspect "+rexSess, "@"+td+"/inspect.json",
		r+"block ls -s "+rexSess, "@"+td+"/block-ls.json",
		r+"block call process -s "+rexSess+" -b "+rexClaude, "@"+td+"/process-claude.json",
		r+"block call process -s "+rexSess+" -b "+rexCodex, "@"+td+"/process-codex.json",
		r+"block call title -s "+rexSess+" -b "+rexClaude, "@"+td+"/title-claude.json",
		r+"block call title -s "+rexSess+" -b "+rexCodex, "@"+td+"/title-codex.json",
		r+"block call process -s "+rexSess+" -b block:new", `{"child":{"pid":99},"foreground":{"pid":75206}}`,
		r+"window new", `{"window_id":"window:n","block_ids":["block:new"],"revision":3}`,
		r+"-C bad", "!fail")
	f.on("ps", "-axo", "75205 1 claude\\n75206 99 claude\\n76399 1 codex\\n")
	Use(NewRex(data, t.TempDir(), from, client))
	sessionsMu.Lock()
	clear(sessionOf)
	sessionsMu.Unlock()
	watched := 0
	startWatch = func() { watched++ }
	t.Cleanup(func() {
		Use(tmuxMux{})
		if watched == 0 && t.Name() == "TestRexWorkflow" {
			t.Error("dispatch/handoff did not start watch under Rex")
		}
	})
	return f, data
}

func TestRexScan(t *testing.T) {
	f, data := newRexFake(t, "", "")
	projects, free, live, err := Scan(t.TempDir(), data)
	if err != nil {
		t.Fatal(err)
	}
	if len(projects) != 1 || len(free) != 0 || len(projects[0].Agents) != 2 {
		t.Fatalf("projects = %+v, free = %+v", projects, free)
	}
	p := projects[0]
	if p.Session != "proj" || p.SessionKey != rexSess {
		t.Errorf("project = %q %q", p.Session, p.SessionKey)
	}
	byKind := map[agent.Kind]agent.Agent{}
	for _, a := range p.Agents {
		byKind[a.Kind] = a
	}
	cl, cx := byKind[agent.KindClaude], byKind[agent.KindCodex]
	if cl.PaneID != rexClaude || cl.Title != "W1 done report" || cl.Path != "/tmp/work" || cl.WindowIndex != "1" {
		t.Errorf("claude = %+v", cl)
	}
	if cx.PaneID != rexCodex || cx.Label != "cx" || cx.WindowIndex != "2" || cx.PaneIndex != "0" || cx.SessionKey != rexSess {
		t.Errorf("codex = %+v", cx)
	}
	if !slices.Equal(live, []string{rexClaude, rexCodex}) {
		t.Errorf("live = %q", live)
	}
	_ = f
}

func TestRexWorkflow(t *testing.T) {
	old := moveSettle
	moveSettle = 0
	t.Cleanup(func() { moveSettle = old })
	f, data := newRexFake(t, "", "")
	dir := t.TempDir()
	r := "--autostart=false"

	// dispatch from Claude: a window without focus, through an interactive shell.
	if _, err := Dispatch(data, rexClaude, "fix-it", dir, "do it", Worker{CLI: "claude"}); err != nil {
		t.Fatal(err)
	}
	prompts, _ := filepath.Glob(filepath.Join(data, "prompts", "session:22222222-2222-7333-8444-555555555555-fix-it-*.md"))
	if len(prompts) != 1 {
		t.Fatalf("prompts: %v", prompts)
	}
	calls := f.calls("rex")
	if want := []string{r, "window", "new", "fix-it", "-s", rexSess, "-c", dir, "--focus=false", "--json", "--",
		"/bin/zsh", "-ic", `trap : INT; claude --permission-mode auto -n 'fix-it' "$(cat '` + prompts[0] + `')"; while [ -n "$(jobs -s)" ]; do fg; done; exec '/bin/zsh' -i`}; !slices.EqualFunc(calls, [][]string{want}, slices.Equal) && !slices.ContainsFunc(calls, func(c []string) bool { return slices.Equal(c, want) }) {
		t.Errorf("window new not sent as %q:\n%q", want, calls)
	}
	if r := agent.ReadReport(agent.ReportsDir(data), "block:new"); r == nil || r.Session != "proj" {
		t.Errorf("record = %+v", r)
	}
	if agent.LoadStages(filepath.Join(data, "stages"))[rexClaude] != agent.Orchestrator {
		t.Error("caller not orchestrator")
	}
	if got, _ := Role(data, rexClaude); got != "orchestrator" {
		t.Errorf("role = %q", got)
	}

	// report from Codex: typed into the Claude orchestrator, then Enter.
	msg := "ok; $(rm -rf x) `y`"
	if _, err := Report(data, rexCodex, "done", msg); err != nil {
		t.Fatal(err)
	}
	screen := filepath.Join(t.TempDir(), "screen")
	put(t, screen, claudeScreen("[report] cx done: "+msg, claudeFoot))
	resp, _ := os.ReadFile(filepath.Join(f.dir, "rex.resp"))
	put(t, filepath.Join(f.dir, "rex.resp"), r+" capture --format vt\t@"+screen+"\n"+string(resp))
	f.calls("rex")
	d := deliverer{stateDir: t.TempDir(), dataDir: data, settled: map[string]bool{}, woken: map[string]bool{}, lost: map[string]int{}}
	if err := d.send(rexCodex, rexClaude, "75205", ""); err != nil {
		t.Fatal(err)
	}
	calls = f.calls("rex")
	sent, _ := os.ReadFile(filepath.Join(f.dir, "stdin"))
	if string(sent) != "[report] cx done: "+msg {
		t.Errorf("typed %q", sent)
	}
	if !slices.ContainsFunc(calls, func(c []string) bool { return slices.Equal(c, []string{r, "send", "-s", rexSess, "-b", rexClaude}) }) ||
		!slices.Equal(calls[len(calls)-1], []string{r, "send-key", "enter", "-s", rexSess, "-b", rexClaude}) {
		t.Errorf("report calls: %q", calls)
	}

	// A report aimed at a shell is saved, not typed.
	_ = os.Remove(filepath.Join(f.dir, "stdin"))
	f.on("ps", "-axo", "76399 1 codex\\n75205 1 -zsh\\n75206 99 claude\\n")
	if _, err := Report(data, rexCodex, "blocked", "need $(whoami)"); err != nil {
		t.Fatal(err)
	}
	if err := Deliver(t.TempDir(), data); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(f.dir, "stdin")); err == nil {
		t.Error("typed into a shell")
	}
	if slices.ContainsFunc(f.calls("rex"), func(c []string) bool { return slices.Contains(c, "send-key") }) {
		t.Error("pressed Enter in a shell")
	}
	if r := agent.ReadReport(agent.ReportsDir(data), rexCodex); r == nil || r.Status != "blocked" || r.Session != "proj" || r.Window != "cx" {
		t.Errorf("record = %+v", r)
	}

	// handoff: a new window of the same name; records move; the old block closes.
	_ = agent.WriteStages(filepath.Join(data, "stages"), map[string]agent.Role{rexClaude: agent.Orchestrator, rexCodex: agent.Standing})
	_ = agent.LogStage(filepath.Join(data, "stage-events"), rexCodex, agent.Worker, time.Unix(100, 0))
	_ = os.WriteFile(filepath.Join(data, "prompts", "session:22222222-2222-7333-8444-555555555555-cx-1.md"), []byte("task\n\n"+workerProtocol("/am", "cx", "")), 0o644)
	if _, err := Handoff(data, rexClaude, "cx", Worker{CLI: "claude"}); err != nil {
		t.Fatal(err)
	}
	calls = f.calls("rex")
	if !slices.ContainsFunc(calls, func(c []string) bool {
		return len(c) > 5 && c[1] == "window" && c[3] == "cx" && c[7] == "/tmp/work"
	}) || !slices.Equal(calls[len(calls)-1], []string{r, "block", "close", "-s", rexSess, rexCodex}) {
		t.Errorf("handoff calls: %q", calls)
	}
	if rec := agent.ReadReport(agent.ReportsDir(data), "block:new"); rec == nil || rec.CLI != "claude" || rec.Status != "" || rec.Window != "cx" {
		t.Errorf("moved record = %+v", rec)
	}
	if agent.ReadReport(agent.ReportsDir(data), rexCodex) != nil {
		t.Error("old record left behind")
	}
	if agent.LoadStages(filepath.Join(data, "stages"))["block:new"] != agent.Standing {
		t.Error("role not moved")
	}
	if got := agent.Started(filepath.Join(data, "stage-events"), "block:new", time.Now()); got.Unix() != 100 {
		t.Errorf("journal not moved: start %v", got)
	}
}

func TestRexFocus(t *testing.T) {
	const (
		r           = "--autostart=false"
		rexCodexWin = "window:00000014-2222-7333-8444-555555555555"
	)

	t.Run("same_session_with_client", func(t *testing.T) {
		f, _ := newRexFake(t, rexClaude, "client:1")
		if err := Focus(rexSess, rexCodex); err != nil {
			t.Fatal(err)
		}
		calls := f.calls("rex")
		want := [][]string{
			{r, "-C", "client:1", "do", "session.select", "session_id=" + rexSess, "window_id=" + rexCodexWin},
			{r, "focus", "-s", rexSess, rexCodex},
		}
		if len(calls) < 2 || !slices.EqualFunc(calls[len(calls)-2:], want, slices.Equal) {
			t.Errorf("same session with client: %q", calls)
		}
	})

	t.Run("same_session_remote_control_off", func(t *testing.T) {
		f, _ := newRexFake(t, rexClaude, "bad")
		if err := Focus(rexSess, rexCodex); err != nil {
			t.Fatalf("expected nil error when select fails in same session, got: %v", err)
		}
		calls := f.calls("rex")
		want := [][]string{
			{r, "-C", "bad", "do", "session.select", "session_id=" + rexSess, "window_id=" + rexCodexWin},
			{r, "focus", "-s", rexSess, rexCodex},
		}
		if len(calls) < 2 || !slices.EqualFunc(calls[len(calls)-2:], want, slices.Equal) {
			t.Errorf("same session with failing select: %q", calls)
		}
	})

	t.Run("same_session_no_client", func(t *testing.T) {
		f, _ := newRexFake(t, rexClaude, "")
		if err := Focus(rexSess, rexCodex); err != nil {
			t.Fatal(err)
		}
		calls := f.calls("rex")
		if len(calls) == 0 || !slices.Equal(calls[len(calls)-1], []string{r, "focus", "-s", rexSess, rexCodex}) {
			t.Errorf("same session with no client: %q", calls)
		}
		if slices.ContainsFunc(calls, func(c []string) bool { return slices.Contains(c, "do") || slices.Contains(c, "inspect") }) {
			t.Errorf("same session with no client should only focus: %q", calls)
		}
	})

	t.Run("same_session_gone_block", func(t *testing.T) {
		f, _ := newRexFake(t, rexClaude, "client:1")
		if err := Focus(rexSess, "block:gone"); err == nil || !strings.Contains(err.Error(), "no Rex block") {
			t.Errorf("gone block in same session: %v", err)
		}
		if slices.ContainsFunc(f.calls("rex"), func(c []string) bool { return slices.Contains(c, "do") || slices.Contains(c, "focus") }) {
			t.Error("moved the app for a block that is gone")
		}
	})

	t.Run("other_session", func(t *testing.T) {
		f, _ := newRexFake(t, rexClaude, "client:1")
		// Another session: the app is asked for the agent's own tab, here the second.
		const other, window = "session:other", "window:00000002-other"
		f.on("rex", r+" ls", "@testdata/rex/ls.json",
			r+" session inspect "+other, `{"session_id":"`+other+`","windows":[`+
				`{"window_id":"window:00000001-other","layers":[{"blocks":[{"block_id":"block:x","creator_name":"`+rexTerminal+`"}]}]},`+
				`{"window_id":"`+window+`","layers":[{"blocks":[{"block_id":"block:o","creator_name":"`+rexTerminal+`"}]}]}]}`,
			r+" block ls -s "+rexSess, "@testdata/rex/block-ls.json",
			r+" -C bad", "!fail")
		f.calls("rex") // clear the log
		if err := Focus(other, "block:o"); err != nil {
			t.Fatal(err)
		}
		calls := f.calls("rex")
		want := [][]string{
			{r, "-C", "client:1", "do", "session.select", "session_id=" + other, "window_id=" + window},
			{r, "focus", "-s", other, "block:o"},
		}
		if len(calls) < 2 || !slices.EqualFunc(calls[len(calls)-2:], want, slices.Equal) {
			t.Errorf("other session: %q", calls)
		}
		// A block that is gone shows an error, not another tab.
		f.calls("rex")
		if err := Focus(other, "block:gone"); err == nil || !strings.Contains(err.Error(), "no Rex block") {
			t.Errorf("gone block: %v", err)
		}
		if slices.ContainsFunc(f.calls("rex"), func(c []string) bool { return slices.Contains(c, "do") || slices.Contains(c, "focus") }) {
			t.Error("moved the app for a block that is gone")
		}
		// A whole session has no tab to ask for.
		if err := ShowSession(other); err != nil {
			t.Fatal(err)
		}
		if calls := f.calls("rex"); !slices.Equal(calls[len(calls)-1], []string{r, "-C", "client:1", "do", "session.select", "session_id=" + other}) {
			t.Errorf("show session: %q", calls)
		}
		Use(NewRex(t.TempDir(), "", rexClaude, "bad"))
		f.calls("rex")
		if err := Focus(other, "block:o"); err == nil || !strings.Contains(err.Error(), "Remote Control") {
			t.Errorf("refused select: %v", err)
		}
		if slices.ContainsFunc(f.calls("rex"), func(c []string) bool { return slices.Contains(c, "focus") }) {
			t.Error("focused after the session could not be shown")
		}
	})
}

// A tab nobody renamed shows the program's title, as the app does; a tab the
// user named shows that name. Lookups and records keep the stored label.
func TestRexTabNames(t *testing.T) {
	const placeholder = "Window 55555555" // the first window of inspect.json
	for _, c := range []struct{ label, title, want string }{
		{placeholder, "✳ Fix the parser", "Fix the parser"},
		{"api", "✳ Fix the parser", "api"},
		{"Window 0badcafe", "✳ Fix the parser", "Window 0badcafe"}, // not this window's id
		{placeholder, "", "claude"},
		{placeholder, "✳ ", "claude"},
	} {
		f, data := newRexFake(t, "", "")
		inspect, err := os.ReadFile("testdata/rex/inspect.json")
		if err != nil {
			t.Fatal(err)
		}
		// The first matching line answers, so these go before the recorded ones.
		recorded, err := os.ReadFile(filepath.Join(f.dir, "rex.resp"))
		if err != nil {
			t.Fatal(err)
		}
		var renamed bytes.Buffer
		if err := json.Compact(&renamed, []byte(strings.Replace(string(inspect), placeholder, c.label, 1))); err != nil {
			t.Fatal(err)
		}
		writeLines(t, filepath.Join(f.dir, "rex.resp"),
			"--autostart=false session inspect\t"+renamed.String(),
			"--autostart=false block call title -s "+rexSess+" -b "+rexClaude+"\t"+`{"title":"`+c.title+`"}`,
			strings.TrimSuffix(string(recorded), "\n"))
		projects, _, _, err := Scan(t.TempDir(), data)
		if err != nil || len(projects) != 1 {
			t.Fatal(projects, err)
		}
		var a agent.Agent
		for _, x := range projects[0].Agents {
			if x.PaneID == rexClaude {
				a = x
			}
		}
		if a.Label != c.want || a.WindowName != c.label {
			t.Errorf("label %q title %q: shows %q (want %q), window %q", c.label, c.title, a.Label, c.want, a.WindowName)
		}
		if id, _, err := mux.findWindow(rexSess, c.label); id != rexClaude {
			t.Errorf("findWindow(%q) = %q, %v", c.label, id, err)
		}
		if names, err := mux.windowNames(rexSess); !slices.Contains(names, c.label) {
			t.Errorf("windowNames = %q, %v", names, err)
		}
		if _, _, window, err := mux.locate(rexClaude); window != c.label {
			t.Errorf("locate = %q, %v", window, err)
		}
	}
}

// Two agents in one unnamed tab: each card shows its own title and pane number.
// A generic title gives the CLI's name, also as the card's title line.
func TestRexTabNamesInASplitTab(t *testing.T) {
	f, data := newRexFake(t, "", "")
	recorded, err := os.ReadFile(filepath.Join(f.dir, "rex.resp"))
	if err != nil {
		t.Fatal(err)
	}
	writeLines(t, filepath.Join(f.dir, "rex.resp"),
		"--autostart=false session inspect\t"+`{"session_id":"`+rexSess+`","label":"proj","windows":[{"window_id":"window:00000012-2222-7333-8444-555555555555","label":"Window 55555555","layers":[{"blocks":[`+
			`{"block_id":"`+rexClaude+`","creator_name":"`+rexTerminal+`"},{"block_id":"`+rexCodex+`","creator_name":"`+rexTerminal+`"}]}]}]}`,
		"--autostart=false block call title -s "+rexSess+" -b "+rexCodex+"\t"+`{"title":"codex"}`,
		strings.TrimSuffix(string(recorded), "\n"))
	projects, _, _, err := Scan(t.TempDir(), data)
	if err != nil || len(projects) != 1 {
		t.Fatal(projects, err)
	}
	got := map[string]string{}
	for _, a := range projects[0].Agents {
		got[a.PaneID] = a.Label + " / " + a.Title
	}
	want := map[string]string{rexClaude: "W1 done report.0 / W1 done report", rexCodex: "codex.1 / codex"}
	if !mapsEqual(got, want) {
		t.Errorf("cards = %q, want %q", got, want)
	}
	p := pane{windowID: "window:55555555", windowName: "Window 55555555"}
	if name := shownName(agent.KindAntigravity, p); name != "agy" {
		t.Errorf("untitled agy tab shows %q", name)
	}
}

func TestNearerAncestor(t *testing.T) {
	chain := []string{"10", "9", "5", "1"}
	for _, c := range []struct{ tm, rx, want string }{
		{"5", "9", "rex"}, {"9", "5", "tmux"}, {"", "5", "rex"}, {"77", "88", "tmux"}, {"", "", "tmux"},
	} {
		if got := nearer(chain, c.tm, c.rx); got != c.want {
			t.Errorf("nearer(tmux %s, rex %s) = %s, want %s", c.tm, c.rx, got, c.want)
		}
	}
	t.Setenv("TMUX", "")
	t.Setenv("TMUX_PANE", "")
	t.Setenv("REX_BLOCK", "block:1")
	if Detect() != "rex" {
		t.Error("REX_BLOCK alone should pick rex")
	}
	t.Setenv("REX_BLOCK", "")
	if Detect() != "tmux" {
		t.Error("nothing set should pick tmux")
	}
}

// Each backend prunes records of panes it doesn't see. With the Rex records
// under DATA_DIR/rex, pruning, shipping and restoring in one leaves the other's.
func TestBackendsKeepSeparateData(t *testing.T) {
	root := t.TempDir()
	rexData := filepath.Join(root, "rex")
	seed := func(dir, pane string) {
		_ = agent.WriteStages(filepath.Join(dir, "stages"), map[string]agent.Role{pane: agent.Orchestrator})
		_ = agent.LogStage(filepath.Join(dir, "stage-events"), pane, agent.Worker, time.Unix(100, 0))
		_ = agent.WriteReport(agent.ReportsDir(dir), strings.TrimPrefix(pane, "%"), agent.Report{Task: "t"})
	}
	snapshot := func(dir string) map[string]string {
		m := map[string]string{}
		for _, n := range []string{"stages", "stage-events", "reports/5", "reports/" + rexClaude} {
			if b, err := os.ReadFile(filepath.Join(dir, n)); err == nil {
				m[n] = string(b)
			}
		}
		return m
	}
	seed(root, "%5")
	seed(rexData, rexClaude)
	tmuxBefore, rexBefore := snapshot(root), snapshot(rexData)
	if len(tmuxBefore) != 3 || len(rexBefore) != 3 {
		t.Fatalf("seed: %v %v", tmuxBefore, rexBefore)
	}
	ship := func(dir, pane string) {
		a := agent.Agent{PaneID: pane, Session: "s"}
		if err := agent.AppendScorecard(filepath.Join(root, "scorecard.md"), a, agent.Accepted, time.Unix(0, 0), time.Unix(60, 0)); err != nil {
			t.Fatal(err)
		}
		_ = agent.ForgetPane(filepath.Join(dir, "stage-events"), pane)
		_ = agent.RemoveReport(agent.ReportsDir(dir), strings.TrimPrefix(pane, "%"))
	}

	// tmux: a refresh that sees another pane, a restore, then ship.
	f := newFake(t)
	f.on("tmux", "list-panes -a", "%9\\t100\\ts\\t1\\tw\\tzsh\\t/\\t0\\t\\t1\\t1\\t\\n")
	f.on("ps", "-axo", "100 1 claude\\n")
	_, _, live, err := Scan(t.TempDir(), root)
	if err != nil || !slices.Equal(live, []string{"%9"}) {
		t.Fatalf("tmux scan: %q, %v", live, err)
	}
	agent.PruneReports(agent.ReportsDir(root), live)
	_ = agent.SaveStages(filepath.Join(root, "stages"), agent.LoadStages(filepath.Join(root, "stages")), live)
	_ = os.WriteFile(filepath.Join(root, "resume"), []byte("s\t1\t0\t%9\tsid\t/\t0\tclaude\n"), 0o644)
	if _, err := Restore(filepath.Join(root, "resume"), filepath.Join(root, "stages"), filepath.Join(root, "stage-events"), agent.ReportsDir(root)); err != nil {
		t.Fatal(err)
	}
	ship(root, "%9")
	if got := snapshot(rexData); !mapsEqual(got, rexBefore) {
		t.Errorf("tmux side changed Rex records:\n%v\nwant %v", got, rexBefore)
	}

	// Rex: the reverse, from a clean tmux seed. Rex keeps every live block's record.
	seed(root, "%5")
	tmuxBefore = snapshot(root)
	newRexFake(t, "", "")
	Use(NewRex(rexData, t.TempDir(), "", ""))
	_, _, live, err = Scan(t.TempDir(), rexData)
	if err != nil {
		t.Fatal(err)
	}
	agent.PruneReports(agent.ReportsDir(rexData), live)
	_ = agent.SaveStages(filepath.Join(rexData, "stages"), agent.LoadStages(filepath.Join(rexData, "stages")), live)
	if got := snapshot(rexData); !mapsEqual(got, rexBefore) {
		t.Errorf("Rex refresh dropped records of live blocks: %v", got)
	}
	ship(rexData, rexClaude)
	if got := snapshot(root); !mapsEqual(got, tmuxBefore) {
		t.Errorf("Rex side changed tmux records:\n%v\nwant %v", got, tmuxBefore)
	}
	if card, _ := os.ReadFile(filepath.Join(root, "scorecard.md")); strings.Count(string(card), "| accepted |") != 2 {
		t.Errorf("shared scorecard:\n%s", card)
	}
}

func mapsEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

// An agent suspended (ctrl+z) under the orchestrator's shell is still in the
// block's tree, but the shell is in front: nothing is typed.
func TestRexNoTypingOverSuspendedAgent(t *testing.T) {
	f, data := newRexFake(t, "", "")
	_ = agent.WriteStages(filepath.Join(data, "stages"), map[string]agent.Role{rexClaude: agent.Orchestrator})
	f.on("rex",
		"--autostart=false ls", "@testdata/rex/ls.json",
		"--autostart=false block call process -s "+rexSess+" -b "+rexClaude, `{"child":{"pid":9998,"name":"zsh"},"foreground":{"pid":9998,"name":"zsh"}}`,
		"--autostart=false session inspect", "@testdata/rex/inspect.json",
		"--autostart=false block ls", "@testdata/rex/block-ls.json")
	f.on("ps", "-axo", "9998 1 -zsh\\n75205 9998 claude\\n")
	if _, err := Report(data, rexCodex, "done", "x $(whoami)"); err != nil {
		t.Fatal(err)
	}
	if err := Deliver(t.TempDir(), data); err != nil {
		t.Fatal(err)
	}
	if rec := agent.ReadReport(agent.ReportsDir(data), rexCodex); rec == nil || rec.Msg != "x $(whoami)" || rec.Pending != "" {
		t.Fatalf("missing saved report: %+v", rec)
	}
	if slices.ContainsFunc(f.calls("rex"), func(c []string) bool { return slices.Contains(c, "send") || slices.Contains(c, "send-key") }) {
		t.Error("typed into the shell")
	}
}

// Ship cleanup under tmux must see a Rex pane working in the worktree, and the reverse.
func TestOtherPaneDirsSeesBothBackends(t *testing.T) {
	f, _ := newRexFake(t, "", "")
	f.on("tmux", "list-sessions", "proj", "list-panes -a", "%3\\t100\\tproj\\t1\\tw1\\tzsh\\t/tmp/tm\\t0\\ttitle\\t1\\t1\\t\\n")
	for _, m := range []Mux{tmuxMux{}, NewRex("", "", "", "")} {
		Use(m)
		dirs, err := otherPaneDirs("%9")
		if err != nil || !slices.Contains(dirs, "/tmp/work") || !slices.Contains(dirs, "/tmp/tm") {
			t.Errorf("%s: dirs = %q, %v", m.Name(), dirs, err)
		}
	}
}

func TestRexQuitDuringPaste(t *testing.T) {
	f, _ := newRexFake(t, "", "")
	pid, err := mux.typeText(rexClaude, "message")
	if err != nil {
		t.Fatal(err)
	}
	f.on("rex", "--autostart=false block call process", `{"foreground":{"pid":99,"name":"zsh"}}`)
	if err := mux.enter(rexClaude, pid); err != errNotAgent {
		t.Fatalf("enter: %v", err)
	}
	for _, c := range f.calls("rex") {
		if slices.Contains(c, "send-key") {
			t.Fatal("submitted to shell")
		}
	}
}

func TestRexFailedWorkerStart(t *testing.T) {
	f, data := newRexFake(t, "", "")
	old, settle := moveWait, moveSettle
	moveWait, moveSettle = 0, 0
	t.Cleanup(func() { moveWait, moveSettle = old, settle })
	// The requested CLI exists, but is suspended under the foreground shell.
	f.on("ps", "-axo", "75206 1 zsh\\n88 75206 claude\\n")
	w := Worker{CLI: "claude"}
	if _, err := Dispatch(data, rexClaude, "cx-new", t.TempDir(), "task", w); err == nil || !strings.Contains(err.Error(), "did not start") {
		t.Fatalf("dispatch: %v", err)
	}
	if agent.ReadReport(agent.ReportsDir(data), "block:new") != nil {
		t.Fatal("recorded failed dispatch")
	}
	if err := agent.WriteReport(agent.ReportsDir(data), rexCodex, agent.Report{Task: "cx"}); err != nil {
		t.Fatal(err)
	}
	writeLines(t, filepath.Join(data, "prompts", rexSess+"-cx-1.md"), "task")
	if _, err := Handoff(data, rexClaude, "cx", w); err == nil || !strings.Contains(err.Error(), "did not start") {
		t.Fatalf("handoff: %v", err)
	}
	if agent.ReadReport(agent.ReportsDir(data), rexCodex) == nil {
		t.Fatal("lost old worker")
	}
	closed := 0
	for _, c := range f.calls("rex") {
		if slices.Contains(c, "close") {
			closed++
			if c[len(c)-1] != "block:new" {
				t.Fatalf("closed %v", c)
			}
		}
	}
	if closed != 2 {
		t.Fatalf("closed %d failed windows", closed)
	}
}

func TestRexHandoffKeepsEarlyReport(t *testing.T) {
	_, data := newRexFake(t, "", "")
	old := moveSettle
	moveSettle = 0
	t.Cleanup(func() { moveSettle = old })
	dir := agent.ReportsDir(data)
	writeLines(t, filepath.Join(data, "prompts", rexSess+"-cx-1.md"), "task")
	if err := agent.WriteReport(dir, rexCodex, agent.Report{Task: "cx", Rounds: 1}); err != nil {
		t.Fatal(err)
	}
	if err := agent.WriteReport(dir, "block:new", agent.Report{Status: "done", Msg: "ready", Rounds: 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := Handoff(data, rexClaude, "cx", Worker{CLI: "claude"}); err != nil {
		t.Fatal(err)
	}
	if rec := agent.ReadReport(dir, "block:new"); rec == nil || rec.Rounds != 2 || rec.Task != "cx" || rec.Msg != "ready" || rec.Status != "done" {
		t.Fatalf("record: %+v", rec)
	}
}

func TestRexLauncherReturnsToShell(t *testing.T) {
	shell, err := exec.LookPath("zsh")
	if err != nil {
		t.Skip("requires zsh")
	}
	t.Setenv("SHELL", shell)
	if _, err := exec.LookPath("script"); err != nil {
		t.Skip("requires script(1)")
	}
	dir := t.TempDir()
	t.Setenv("ZDOTDIR", dir)
	if err := os.WriteFile(filepath.Join(dir, ".zshrc"), []byte(`if [[ -z $ZSH_EXECUTION_STRING ]]; then echo READY_SHELL; exit; fi`), 0600); err != nil {
		t.Fatal(err)
	}
	for name, line := range map[string]string{"nonzero": "exit 3", "SIGINT": "kill -INT $$"} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			argv := execArgv([]string{"/bin/sh", "-c", line})
			// A controlling terminal enables zsh job control and SIGINT handling.
			var cmd *exec.Cmd
			switch runtime.GOOS {
			case "darwin":
				cmd = exec.CommandContext(ctx, "script", append([]string{"-q", "/dev/null"}, argv...)...)
			case "linux":
				cmd = exec.CommandContext(ctx, "script", "-q", "-c", shellQuote(argv[0])+" -ic "+shellQuote(argv[2]), "/dev/null")
			default:
				t.Skip("requires a supported script(1)")
			}
			cmd.WaitDelay = time.Second
			if _, err := cmd.StdinPipe(); err != nil {
				t.Fatal(err)
			}
			out, err := cmd.CombinedOutput()
			if err != nil || !strings.Contains(string(out), "READY_SHELL") {
				t.Fatalf("replacement shell did not start: %v, %s", err, out)
			}
		})
	}
}

// The agy command starts with "command", which is not the CLI Rex must see.
func TestRexLaunchAgy(t *testing.T) {
	f, data := newRexFake(t, "", "")
	t.Setenv("HOME", data)
	settle := moveSettle
	moveSettle = 0
	t.Cleanup(func() { moveSettle = settle })
	f.on("ps", "-axo", "75205 1 claude\\n75206 99 agy -i task\\n")
	out, err := Dispatch(data, rexClaude, "gem", t.TempDir(), "task", Worker{})
	if err != nil || !strings.Contains(out, "remote control is off") {
		t.Fatalf("dispatch = %q, %v", out, err)
	}
	if slices.ContainsFunc(f.calls("rex"), func(c []string) bool { return slices.Contains(c, "send") || slices.Contains(c, "send-key") }) {
		t.Error("typed into the agy window")
	}
}

func TestProgressSessionWithoutTerminal(t *testing.T) {
	f, data := newRexFake(t, "", "")
	f.on("rex", "--autostart=false ls", `{"sessions":[{"session_id":"session:empty"}]}`, "--autostart=false session inspect", `{"session_id":"session:empty","label":"empty","windows":[]}`)
	p, free, extra, live, _, err := ScanBoard(t.TempDir(), data)
	if err != nil || len(p)+len(free)+len(live) != 0 || len(extra) != 1 || extra[0].Session != "empty" {
		t.Fatal(err, p, free, extra, live)
	}
}

// TestRexFastScanMatchesLegacy verifies that the batched `rex do` scan gives the
// exact same projects, agents, states, titles, paths, free/withoutTerminal lists,
// and live list as the legacy multi-command path across Claude, Codex, agy, a
// shell, a floating layer, a non-terminal block, a session without terminals, an
// untitled tab, screens over 60 lines, and non-ASCII text, while issuing only
// `1 ls + 1 do per session`.
func TestRexFastScanMatchesLegacy(t *testing.T) {
	const (
		r          = "--autostart=false "
		sessAlpha  = "session:11111111-2222-7333-8444-555555555555"
		sessFree   = "session:22222222-2222-7333-8444-555555555555"
		sessNoTerm = "session:33333333-2222-7333-8444-555555555555"
		winUntit   = "window:00000001-2222-7333-8444-111111111111"
		winCodex   = "window:00000002-2222-7333-8444-222222222222"
		winFree    = "window:00000003-2222-7333-8444-333333333333"
		winNoTerm  = "window:00000004-2222-7333-8444-444444444444"
		blkClaude  = "block:aaaaaaaa-2222-7333-8444-555555555555"
		blkNonTerm = "block:bbbbbbbb-2222-7333-8444-555555555555"
		blkAgy     = "block:cccccccc-2222-7333-8444-555555555555"
		blkCodex   = "block:dddddddd-2222-7333-8444-555555555555"
		blkShell   = "block:eeeeeeee-2222-7333-8444-555555555555"
		blkFreeSh  = "block:ffffffff-2222-7333-8444-555555555555"
		blkNotes   = "block:99999999-2222-7333-8444-555555555555"
	)

	// Build a 75-line Claude screen where line 2 has a stale "working" spinner
	// (which MUST be dropped by the 60-line tail limit; otherwise FromPane picks
	// Thinking over Waiting) and the bottom has a non-ASCII permission prompt.
	var claudeLines []string
	claudeLines = append(claudeLines, "header", "✢ Old work… (9s · ↓ 1.2k tokens)")
	for i := 3; i <= 73; i++ {
		claudeLines = append(claudeLines, "scroll line café 日本語")
	}
	claudeLines = append(claudeLines, "Allow execution of: café-tool", "❯ 1. Yes, allow once")
	claudeScreenRaw := strings.Join(claudeLines, "\n") + "\n"
	claudeScreenUntrimmed := strings.TrimSpace(claudeScreenRaw)

	// Build a 70-line Codex screen with a stale working line before the last 60
	// lines and non-ASCII idle text at the bottom.
	var codexLines []string
	codexLines = append(codexLines, "boot", "✢ Stale… (5s)")
	for i := 3; i <= 69; i++ {
		codexLines = append(codexLines, "codex output résumé")
	}
	codexLines = append(codexLines, "› Ready — 日本語")
	codexScreenRaw := strings.Join(codexLines, "\n") + "\n"
	codexScreenUntrimmed := strings.TrimSpace(codexScreenRaw)

	agyScreenRaw := "log line\n⠋ Running café task…\n"
	agyScreenTail := strings.TrimSpace(agyScreenRaw)

	lsJSON := `{"sessions":[` +
		`{"session_id":"` + sessAlpha + `","label":"alpha"},` +
		`{"session_id":"` + sessFree + `","label":"free-proj"},` +
		`{"session_id":"` + sessNoTerm + `","label":"no-term"}` +
		`]}`
	inspectAlpha := `{"session_id":"` + sessAlpha + `","label":"alpha","windows":[` +
		`{"window_id":"` + winUntit + `","label":"Window 11111111","layers":[` +
		`{"kind":"tiled","blocks":[` +
		`{"block_id":"` + blkClaude + `","creator_name":"` + rexTerminal + `"},` +
		`{"block_id":"` + blkNonTerm + `","creator_name":"com.superlogical.browser"}` +
		`]},` +
		`{"kind":"floating","blocks":[` +
		`{"block_id":"` + blkAgy + `","creator_name":"` + rexTerminal + `"}` +
		`]}]},` +
		`{"window_id":"` + winCodex + `","label":"codex-tab","layers":[` +
		`{"kind":"tiled","blocks":[` +
		`{"block_id":"` + blkCodex + `","creator_name":"` + rexTerminal + `"},` +
		`{"block_id":"` + blkShell + `","creator_name":"` + rexTerminal + `"}` +
		`]}]}]}`
	inspectFree := `{"session_id":"` + sessFree + `","label":"free-proj","windows":[` +
		`{"window_id":"` + winFree + `","label":"sh","layers":[` +
		`{"kind":"tiled","blocks":[{"block_id":"` + blkFreeSh + `","creator_name":"` + rexTerminal + `"}]}]}]}`
	inspectNoTerm := `{"session_id":"` + sessNoTerm + `","label":"no-term","windows":[` +
		`{"window_id":"` + winNoTerm + `","label":"notes","layers":[` +
		`{"kind":"tiled","blocks":[{"block_id":"` + blkNotes + `","creator_name":"com.superlogical.notes"}]}]}]}`

	mustJSON := func(v any) string {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	strPtr := func(s string) *string { return &s }
	intPtr := func(n int) *int { return &n }

	doAlpha := mustJSON(rexScriptResp{
		OK: true, SessionID: sessAlpha, Label: "alpha", BlockCount: intPtr(4),
		Blocks: []rexScriptBlock{
			{
				BlockID: blkClaude, WindowIndex: 1, WindowID: winUntit, WindowLabel: "Window 11111111", PaneIndex: 0,
				Process: &rexProcessResp{
					Child:      &rexProc{PID: 101, Name: "claude", Cwd: "/tmp/proj-a"},
					Foreground: &rexProc{PID: 101, Name: "claude", Cwd: "/tmp/proj-a"},
				},
				Title: "✳ Café parser — fix", Screen: strPtr(claudeScreenUntrimmed),
			},
			{
				BlockID: blkAgy, WindowIndex: 1, WindowID: winUntit, WindowLabel: "Window 11111111", PaneIndex: 1,
				Process: &rexProcessResp{
					Child:      &rexProc{PID: 102, Name: "zsh", Cwd: "/tmp/proj-agy"},
					Foreground: &rexProc{PID: 102, Name: "agy", Cwd: ""}, // empty fg cwd falls back to child cwd
				},
				Title: "agy", Screen: strPtr(agyScreenTail),
			},
			{
				BlockID: blkCodex, WindowIndex: 2, WindowID: winCodex, WindowLabel: "codex-tab", PaneIndex: 0,
				Process: &rexProcessResp{
					Child:      &rexProc{PID: 103, Name: "codex", Cwd: "/tmp/proj-codex"},
					Foreground: &rexProc{PID: 103, Name: "codex", Cwd: "/tmp/proj-codex"},
				},
				Title: "11111111-2222-7333-8444-55555... | résumé review", Screen: strPtr(codexScreenUntrimmed),
			},
			{
				BlockID: blkShell, WindowIndex: 2, WindowID: winCodex, WindowLabel: "codex-tab", PaneIndex: 1,
				Process: &rexProcessResp{
					Child:      &rexProc{PID: 104, Name: "zsh", Cwd: "/tmp/proj-shell"},
					Foreground: &rexProc{PID: 104, Name: "zsh", Cwd: "/tmp/proj-shell"},
				},
				Title: "zsh", Screen: strPtr("$ ls"),
			},
		},
	})
	doFree := mustJSON(rexScriptResp{
		OK: true, SessionID: sessFree, Label: "free-proj", BlockCount: intPtr(1),
		Blocks: []rexScriptBlock{
			{
				BlockID: blkFreeSh, WindowIndex: 1, WindowID: winFree, WindowLabel: "sh", PaneIndex: 0,
				Process: &rexProcessResp{
					Child:      &rexProc{PID: 201, Name: "zsh", Cwd: "/tmp/free"},
					Foreground: &rexProc{PID: 201, Name: "zsh", Cwd: "/tmp/free"},
				},
				Title: "zsh", Screen: strPtr("$"),
			},
		},
	})
	doNoTerm := mustJSON(rexScriptResp{OK: true, SessionID: sessNoTerm, Label: "no-term", BlockCount: intPtr(0)})

	setup := func(t *testing.T, fast bool) (*fake, string, string) {
		f := newFake(t)
		data := t.TempDir()
		stateDir := t.TempDir()
		t.Setenv("HOME", t.TempDir()) // isolate agy/codex local files
		claudeCap := filepath.Join(t.TempDir(), "cap-claude")
		agyCap := filepath.Join(t.TempDir(), "cap-agy")
		codexCap := filepath.Join(t.TempDir(), "cap-codex")
		put(t, claudeCap, claudeScreenRaw)
		put(t, agyCap, agyScreenRaw)
		put(t, codexCap, codexScreenRaw)
		doAlphaFile := filepath.Join(t.TempDir(), "do-alpha.json")
		doFreeFile := filepath.Join(t.TempDir(), "do-free.json")
		doNoTermFile := filepath.Join(t.TempDir(), "do-noterm.json")
		put(t, doAlphaFile, doAlpha)
		put(t, doFreeFile, doFree)
		put(t, doNoTermFile, doNoTerm)

		var pairs []string
		pairs = append(pairs, r+"ls", lsJSON)
		if fast {
			pairs = append(pairs,
				r+"do -s "+sessAlpha, "@"+doAlphaFile,
				r+"do -s "+sessFree, "@"+doFreeFile,
				r+"do -s "+sessNoTerm, "@"+doNoTermFile,
			)
		} else {
			pairs = append(pairs, r+"do -s ", "!fail")
		}
		pairs = append(pairs,
			r+"session inspect "+sessAlpha, inspectAlpha,
			r+"session inspect "+sessFree, inspectFree,
			r+"session inspect "+sessNoTerm, inspectNoTerm,
			r+"block call process -s "+sessAlpha+" -b "+blkClaude, `{"child":{"pid":101,"name":"claude","cwd":"/tmp/proj-a"},"foreground":{"pid":101,"name":"claude","cwd":"/tmp/proj-a"}}`,
			r+"block call process -s "+sessAlpha+" -b "+blkAgy, `{"child":{"pid":102,"name":"zsh","cwd":"/tmp/proj-agy"},"foreground":{"pid":102,"name":"agy","cwd":""}}`,
			r+"block call process -s "+sessAlpha+" -b "+blkCodex, `{"child":{"pid":103,"name":"codex","cwd":"/tmp/proj-codex"},"foreground":{"pid":103,"name":"codex","cwd":"/tmp/proj-codex"}}`,
			r+"block call process -s "+sessAlpha+" -b "+blkShell, `{"child":{"pid":104,"name":"zsh","cwd":"/tmp/proj-shell"},"foreground":{"pid":104,"name":"zsh","cwd":"/tmp/proj-shell"}}`,
			r+"block call process -s "+sessFree+" -b "+blkFreeSh, `{"child":{"pid":201,"name":"zsh","cwd":"/tmp/free"},"foreground":{"pid":201,"name":"zsh","cwd":"/tmp/free"}}`,
			r+"block call title -s "+sessAlpha+" -b "+blkClaude, `{"title":"✳ Café parser — fix"}`,
			r+"block call title -s "+sessAlpha+" -b "+blkAgy, `{"title":"agy"}`,
			r+"block call title -s "+sessAlpha+" -b "+blkCodex, `{"title":"11111111-2222-7333-8444-55555... | résumé review"}`,
			r+"block call title -s "+sessAlpha+" -b "+blkShell, `{"title":"zsh"}`,
			r+"block call title -s "+sessFree+" -b "+blkFreeSh, `{"title":"zsh"}`,
			r+"capture --trim -s "+sessAlpha+" -b "+blkClaude, "@"+claudeCap,
			r+"capture --trim -s "+sessAlpha+" -b "+blkAgy, "@"+agyCap,
			r+"capture --trim -s "+sessAlpha+" -b "+blkCodex, "@"+codexCap,
		)
		f.on("rex", pairs...)
		f.on("ps", "-axo", "101 1 claude\\n102 1 agy\\n103 1 codex\\n104 1 -zsh\\n201 1 -zsh\\n")
		Use(NewRex(data, stateDir, "", ""))
		sessionsMu.Lock()
		clear(sessionOf)
		sessionsMu.Unlock()
		t.Cleanup(func() { Use(tmuxMux{}) })
		return f, stateDir, data
	}

	_, stOld, dataOld := setup(t, false)
	oldProj, oldFree, oldNoTerm, oldLive, oldAll, err := ScanBoard(stOld, dataOld)
	if err != nil {
		t.Fatalf("legacy scan: %v", err)
	}

	fNew, stNew, dataNew := setup(t, true)
	newProj, newFree, newNoTerm, newLive, newAll, err := ScanBoard(stNew, dataNew)
	if err != nil {
		t.Fatalf("fast scan: %v", err)
	}

	if got, want := mustJSON(newProj), mustJSON(oldProj); got != want {
		t.Errorf("projects differ:\nfast:   %s\nlegacy: %s", got, want)
	}
	if got, want := mustJSON(newFree), mustJSON(oldFree); got != want {
		t.Errorf("free differ:\nfast:   %s\nlegacy: %s", got, want)
	}
	if got, want := mustJSON(newNoTerm), mustJSON(oldNoTerm); got != want {
		t.Errorf("withoutTerminal differ:\nfast:   %s\nlegacy: %s", got, want)
	}
	if !slices.Equal(newLive, oldLive) {
		t.Errorf("live differ: fast=%v legacy=%v", newLive, oldLive)
	}
	if !slices.Equal(newAll, oldAll) {
		t.Errorf("allPanes differ: fast=%v legacy=%v", newAll, oldAll)
	}

	// Verify the board contents actually exercised every case.
	if len(newProj) != 1 || len(newProj[0].Agents) != 3 {
		t.Fatalf("projects = %+v", newProj)
	}
	if len(newFree) != 1 || newFree[0].Session != "free-proj" {
		t.Errorf("free = %+v", newFree)
	}
	if len(newNoTerm) != 1 || newNoTerm[0].Session != "no-term" {
		t.Errorf("withoutTerminal = %+v", newNoTerm)
	}
	wantLive := []string{blkClaude, blkAgy, blkCodex, blkShell, blkFreeSh}
	if !slices.Equal(newLive, wantLive) {
		t.Errorf("live = %v, want %v", newLive, wantLive)
	}
	byID := map[string]agent.Agent{}
	for _, a := range newProj[0].Agents {
		byID[a.PaneID] = a
	}
	cl, ag, cx := byID[blkClaude], byID[blkAgy], byID[blkCodex]
	if cl.State != state.Waiting || cl.Label != "Café parser — fix.0" || cl.Title != "Café parser — fix" || cl.Path != "/tmp/proj-a" {
		t.Errorf("claude = %+v", cl)
	}
	if ag.State != state.Thinking || ag.Label != "agy.1" || ag.PaneIndex != "1" || ag.Path != "/tmp/proj-agy" {
		t.Errorf("agy = %+v", ag)
	}
	if cx.State != state.Idle || cx.Label != "codex-tab" || cx.Path != "/tmp/proj-codex" || !strings.Contains(cx.Title, "résumé review") {
		t.Errorf("codex = %+v", cx)
	}

	// Command count check: exactly 1 `ls` + 1 `do` per session (3 sessions => 4 commands).
	calls := fNew.calls("rex")
	if len(calls) != 4 {
		t.Fatalf("rex calls = %d, want 4 (1 ls + 3 do): %q", len(calls), calls)
	}
	lsCount, doCount := 0, 0
	for _, c := range calls {
		if len(c) < 2 {
			t.Fatalf("unexpected rex call: %q", c)
		}
		switch c[1] {
		case "ls":
			lsCount++
		case "do":
			doCount++
		default:
			t.Errorf("unexpected extra rex subcommand %q in %q", c[1], c)
		}
	}
	if lsCount != 1 || doCount != 3 {
		t.Errorf("ls=%d do=%d, want 1 and 3: %q", lsCount, doCount, calls)
	}
}

// runRexScanLua executes the real rexScanLua script against a mocked
// session.view Lua expression when luajit/lua is installed on the host.
// It returns (jsonOutput, true) when executed, or ("", false) if no Lua binary
// is available.
func runRexScanLua(t *testing.T, luaBin, sid, viewExpr string) (string, bool) {
	t.Helper()
	if luaBin == "" {
		return "", false
	}
	harness := `
rex = {
  args = {session_id = ` + strconv.Quote(sid) + `, screens = true},
  call = function(m, _)
    if m == "session.view" then return ` + viewExpr + `, nil end
    return nil, "unexpected rpc " .. tostring(m)
  end,
}
local fn = assert(loadstring(` + strconv.Quote(rexScanLua) + `))
local r = fn()
local function enc(v)
  local tv = type(v)
  if tv == "boolean" then return v and "true" or "false" end
  if tv == "number" then return tostring(v) end
  if tv == "string" then return string.format("%q", v) end
  if tv == "table" then
    local parts = {}
    for k, val in pairs(v) do
      parts[#parts+1] = string.format("%q:%s", tostring(k), enc(val))
    end
    return "{" .. table.concat(parts, ",") .. "}"
  end
  return "null"
end
io.write(enc(r))
`
	out, err := exec.Command(luaBin, "-e", harness).CombinedOutput()
	if err != nil {
		t.Fatalf("%s failed: %v\n%s", luaBin, err, out)
	}
	return string(out), true
}

func findHostLua() string {
	for _, name := range []string{"luajit", "lua5.1", "lua"} {
		if p, err := exec.LookPath(name); err == nil {
			return p
		}
	}
	return ""
}

// TestRexFastScanMissingViewFieldsFallback verifies that missing (nil) windows,
// layers, or blocks in session.view are treated as errors by the script and
// fall back to legacy commands, while a real empty list (`windows = {}` or
// `blocks = {}`) succeeds as an empty session without falling back.
func TestRexFastScanMissingViewFieldsFallback(t *testing.T) {
	luaBin := findHostLua()
	if strings.Contains(rexScanLua, "return t == nil") || strings.Contains(rexScanLua, "or {}") {
		t.Fatalf("rexScanLua must reject nil windows/layers/blocks rather than defaulting to empty")
	}

	const r = "--autostart=false "
	missingCases := []struct {
		name     string
		viewExpr string
		fallback string
	}{
		{
			name:     "missing_windows",
			viewExpr: `{session_id = ` + strconv.Quote(rexSess) + `, label = "proj"}`,
			fallback: `{"ok":false,"error":"invalid windows"}`,
		},
		{
			name:     "missing_layers",
			viewExpr: `{session_id = ` + strconv.Quote(rexSess) + `, label = "proj", windows = {{window_id = "w1", label = "w1"}}}`,
			fallback: `{"ok":false,"error":"invalid layers"}`,
		},
		{
			name:     "missing_blocks",
			viewExpr: `{session_id = ` + strconv.Quote(rexSess) + `, label = "proj", windows = {{window_id = "w1", label = "w1", layers = {{kind = "tiled"}}}}}`,
			fallback: `{"ok":false,"error":"invalid blocks"}`,
		},
	}

	for _, tc := range missingCases {
		t.Run(tc.name, func(t *testing.T) {
			doResp := tc.fallback
			if out, ok := runRexScanLua(t, luaBin, rexSess, tc.viewExpr); ok {
				var parsed rexScriptResp
				if err := json.Unmarshal([]byte(out), &parsed); err != nil || parsed.OK {
					t.Fatalf("rexScanLua for %s returned %s (want ok=false)", tc.name, out)
				}
				doResp = out
			}

			f, data := newRexFake(t, "", "")
			recorded, err := os.ReadFile(filepath.Join(f.dir, "rex.resp"))
			if err != nil {
				t.Fatal(err)
			}
			writeLines(t, filepath.Join(f.dir, "rex.resp"),
				r+"do -s "+rexSess+"\t"+doResp,
				strings.TrimSuffix(string(recorded), "\n"))

			projects, free, live, err := Scan(t.TempDir(), data)
			if err != nil {
				t.Fatalf("Scan failed instead of falling back: %v", err)
			}
			if len(projects) != 1 || len(free) != 0 || len(projects[0].Agents) != 2 {
				t.Fatalf("projects=%+v free=%+v", projects, free)
			}
			if !slices.Equal(live, []string{rexClaude, rexCodex}) {
				t.Errorf("live = %v", live)
			}
			if !slices.ContainsFunc(f.calls("rex"), func(c []string) bool {
				return len(c) >= 3 && c[1] == "session" && c[2] == "inspect"
			}) {
				t.Errorf("expected fallback session inspect for %s", tc.name)
			}
		})
	}

	emptyCases := []struct {
		name     string
		viewExpr string
	}{
		{"real_empty_windows", `{session_id = "session:empty", label = "empty", windows = {}}`},
		{"real_empty_blocks", `{session_id = "session:empty", label = "empty", windows = {{window_id = "w1", label = "w1", layers = {{kind = "tiled", blocks = {}}}}}}`},
	}
	for _, tc := range emptyCases {
		t.Run(tc.name, func(t *testing.T) {
			doResp := `{"ok":true,"session_id":"session:empty","label":"empty","block_count":0}`
			if out, ok := runRexScanLua(t, luaBin, "session:empty", tc.viewExpr); ok {
				doResp = out
			}
			f, data := newRexFake(t, "", "")
			f.on("rex",
				r+"ls", `{"sessions":[{"session_id":"session:empty","label":"empty"}]}`,
				r+"do -s session:empty", doResp,
				r+"session inspect", "!fail",
			)
			projects, free, extra, live, _, err := ScanBoard(t.TempDir(), data)
			if err != nil {
				t.Fatalf("ScanBoard for %s failed: %v", tc.name, err)
			}
			if len(projects) != 0 || len(free) != 0 || len(live) != 0 || len(extra) != 1 || extra[0].Session != "empty" {
				t.Fatalf("got projects=%+v free=%+v extra=%+v live=%v", projects, free, extra, live)
			}
		})
	}
}

// installStatefulRex replaces the fake rex binary with a pass-aware shell
// script (each `ls` call advances the pass counter from 1 to 2, ...) so tests
// can exercise the whole-scan retry when a block closes or moves mid-scan.
func installStatefulRex(t *testing.T, f *fake, body string) string {
	t.Helper()
	passFile := filepath.Join(f.dir, "pass")
	script := "#!/bin/sh\n" +
		"n=$(basename \"$0\")\n" +
		"l=$n; for a in \"$@\"; do l=\"$l$(printf '\\037')$a\"; done\n" +
		"while ! mkdir \"$FAKE_DIR/log.lock\" 2>/dev/null; do :; done\n" +
		"printf '%s\\n' \"$l\" >> \"$FAKE_DIR/log\"\n" +
		"rmdir \"$FAKE_DIR/log.lock\"\n" +
		"PASS_FILE='" + passFile + "'\n" +
		"if [ \"$2\" = \"ls\" ]; then\n" +
		"  p=0; [ -f \"$PASS_FILE\" ] && p=$(cat \"$PASS_FILE\")\n" +
		"  p=$((p + 1)); printf '%s' \"$p\" > \"$PASS_FILE\"\n" +
		"fi\n" +
		"PASS=0; [ -f \"$PASS_FILE\" ] && PASS=$(cat \"$PASS_FILE\")\n" +
		body + "\n"
	if err := os.WriteFile(filepath.Join(f.dir, "rex"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return passFile
}

// TestRexFastScanClosedBlockRetriesOnce verifies that when a block closes
// between view and its process/title/format calls (or in legacy fallback), the
// whole read is discarded and retried once, showing the remaining cards and
// never pruning live blocks' records.
func TestRexFastScanClosedBlockRetriesOnce(t *testing.T) {
	const goneErr = `stream response "control-3" failed: block not found: ` + rexCodex + ` (status=404 code=not_found)`
	strPtr := func(s string) *string { return &s }
	intPtr := func(n int) *int { return &n }

	mustJSON := func(v any) string {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}

	claudeOnly := rexScriptBlock{
		BlockID: rexClaude, WindowIndex: 1, WindowID: "window:00000012-2222-7333-8444-555555555555",
		WindowLabel: "Window 55555555", PaneIndex: 0,
		Process: &rexProcessResp{
			Child:      &rexProc{PID: 75205, Name: "claude", Cwd: "/tmp/work"},
			Foreground: &rexProc{PID: 75205, Name: "claude", Cwd: "/tmp/work"},
		},
		Title: "W1 done report", Screen: strPtr(""),
	}
	pass2Resp := mustJSON(rexScriptResp{
		OK: true, SessionID: rexSess, Label: "proj", BlockCount: intPtr(1),
		Blocks: []rexScriptBlock{claudeOnly},
	})

	cases := []struct {
		name  string
		block rexScriptBlock
	}{
		{
			name: "closed_before_process",
			block: rexScriptBlock{
				BlockID: rexCodex, WindowIndex: 2, WindowID: "window:00000014-2222-7333-8444-555555555555",
				WindowLabel: "cx", PaneIndex: 0, ProcessErr: goneErr,
			},
		},
		{
			name: "closed_before_title",
			block: rexScriptBlock{
				BlockID: rexCodex, WindowIndex: 2, WindowID: "window:00000014-2222-7333-8444-555555555555",
				WindowLabel: "cx", PaneIndex: 0,
				Process:  &rexProcessResp{Foreground: &rexProc{PID: 76399, Name: "codex", Cwd: "/tmp/work"}},
				TitleErr: goneErr,
			},
		},
		{
			name: "closed_before_format",
			block: rexScriptBlock{
				BlockID: rexCodex, WindowIndex: 2, WindowID: "window:00000014-2222-7333-8444-555555555555",
				WindowLabel: "cx", PaneIndex: 0,
				Process:   &rexProcessResp{Foreground: &rexProc{PID: 76399, Name: "codex", Cwd: "/tmp/work"}},
				Title:     "cx",
				ScreenErr: goneErr,
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f, data := newRexFake(t, "", "")
			if err := agent.WriteStages(filepath.Join(data, "stages"), map[string]agent.Role{
				rexClaude: agent.Orchestrator,
				rexCodex:  agent.Standing,
			}); err != nil {
				t.Fatal(err)
			}
			if err := agent.WriteReport(agent.ReportsDir(data), rexClaude, agent.Report{Task: "live-task"}); err != nil {
				t.Fatal(err)
			}
			if err := agent.WriteReport(agent.ReportsDir(data), rexCodex, agent.Report{Task: "gone-task"}); err != nil {
				t.Fatal(err)
			}

			pass1File := filepath.Join(t.TempDir(), "pass1.json")
			pass2File := filepath.Join(t.TempDir(), "pass2.json")
			put(t, pass1File, mustJSON(rexScriptResp{
				OK: true, SessionID: rexSess, Label: "proj", BlockCount: intPtr(2),
				Blocks: []rexScriptBlock{claudeOnly, tc.block},
			}))
			put(t, pass2File, pass2Resp)
			td, _ := filepath.Abs("testdata/rex")
			installStatefulRex(t, f, `
case "$2" in
  ls) cat '`+td+`/ls.json' ;;
  do)
    if [ "$PASS" = "1" ]; then cat '`+pass1File+`'
    else cat '`+pass2File+`'
    fi ;;
  *) exit 1 ;;
esac`)

			projects, _, live, err := Scan(t.TempDir(), data)
			if err != nil {
				t.Fatalf("Scan failed after retry on closed block: %v", err)
			}
			if len(projects) != 1 || len(projects[0].Agents) != 1 || projects[0].Agents[0].PaneID != rexClaude {
				t.Fatalf("projects = %+v, want only %s", projects, rexClaude)
			}
			if !slices.Equal(live, []string{rexClaude}) {
				t.Fatalf("live = %v, want [%s]", live, rexClaude)
			}
			lsCalls := 0
			for _, c := range f.calls("rex") {
				if len(c) >= 2 && c[1] == "ls" {
					lsCalls++
				}
				if len(c) >= 2 && c[1] == "session" {
					t.Errorf("should retry whole scan instead of falling back on gone block: %q", c)
				}
			}
			if lsCalls != 2 {
				t.Errorf("ls calls = %d, want 2 (initial read + 1 retry)", lsCalls)
			}
			agent.PruneReports(agent.ReportsDir(data), live)
			_ = agent.SaveStages(filepath.Join(data, "stages"), agent.LoadStages(filepath.Join(data, "stages")), live)
			if agent.LoadStages(filepath.Join(data, "stages"))[rexClaude] != agent.Orchestrator {
				t.Error("live block's orchestrator role was pruned")
			}
			if rec := agent.ReadReport(agent.ReportsDir(data), rexClaude); rec == nil || rec.Task != "live-task" {
				t.Errorf("live block's report was pruned: %+v", rec)
			}
		})
	}

	t.Run("closed_in_legacy_fallback_retries_once", func(t *testing.T) {
		f, data := newRexFake(t, "", "")
		td, _ := filepath.Abs("testdata/rex")
		inspectOne := filepath.Join(t.TempDir(), "inspect-one.json")
		put(t, inspectOne, `{"session_id":"`+rexSess+`","label":"proj","windows":[{"window_id":"window:00000012-2222-7333-8444-555555555555","label":"Window 55555555","layers":[{"blocks":[{"block_id":"`+rexClaude+`","creator_name":"`+rexTerminal+`"}]}]}]}`)
		installStatefulRex(t, f, `
case "$2" in
  ls) cat '`+td+`/ls.json' ;;
  do) exit 1 ;;
  session)
    if [ "$PASS" = "1" ]; then cat '`+td+`/inspect.json'
    else cat '`+inspectOne+`'
    fi ;;
  block)
    case "$*" in
      *"call process"*"`+rexClaude+`"*) cat '`+td+`/process-claude.json' ;;
      *"call title"*"`+rexClaude+`"*) cat '`+td+`/title-claude.json' ;;
      *"call process"*"`+rexCodex+`"*)
        echo 'Error: block target "`+rexCodex+`" not found' >&2
        exit 3 ;;
    esac ;;
  capture) printf '\n' ;;
esac`)

		projects, _, live, err := Scan(t.TempDir(), data)
		if err != nil {
			t.Fatalf("Scan failed on legacy fallback retry: %v", err)
		}
		if len(projects) != 1 || len(projects[0].Agents) != 1 || projects[0].Agents[0].PaneID != rexClaude {
			t.Fatalf("projects = %+v", projects)
		}
		if !slices.Equal(live, []string{rexClaude}) {
			t.Fatalf("live = %v", live)
		}
		lsCalls := 0
		for _, c := range f.calls("rex") {
			if len(c) >= 2 && c[1] == "ls" {
				lsCalls++
			}
		}
		if lsCalls != 2 {
			t.Errorf("ls calls = %d, want 2", lsCalls)
		}
	})
}

// TestRexFastScanMovedBlockSurvivesRetry verifies that when a block moves from
// session A to session B mid-scan (A reports it gone while B was read before
// the move), discarding the whole read and reading all sessions again finds the
// block in session B with zero pruning.
func TestRexFastScanMovedBlockSurvivesRetry(t *testing.T) {
	const (
		sessA   = rexSess
		sessB   = "session:55555555-2222-7333-8444-555555555555"
		blkA    = rexClaude
		blkMove = rexCodex
		blkB    = "block:66666666-2222-7333-8444-555555555555"
		goneErr = `stream response "control-3" failed: block not found: ` + blkMove + ` (status=404 code=not_found)`
	)
	strPtr := func(s string) *string { return &s }
	intPtr := func(n int) *int { return &n }
	mustJSON := func(v any) string {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}

	f, data := newRexFake(t, "", "")
	f.on("ps", "-axo", "75205 1 claude\\n76399 1 codex\\n75206 1 claude\\n")

	bA := rexScriptBlock{
		BlockID: blkA, WindowIndex: 1, WindowID: "window:wa1", WindowLabel: "a1", PaneIndex: 0,
		Process: &rexProcessResp{Foreground: &rexProc{PID: 75205, Name: "claude", Cwd: "/tmp/a"}},
		Title:   "a1", Screen: strPtr(""),
	}
	bMoveGone := rexScriptBlock{
		BlockID: blkMove, WindowIndex: 2, WindowID: "window:wa2", WindowLabel: "cx", PaneIndex: 0,
		ProcessErr: goneErr,
	}
	bMoveLive := rexScriptBlock{
		BlockID: blkMove, WindowIndex: 2, WindowID: "window:wb2", WindowLabel: "cx", PaneIndex: 0,
		Process: &rexProcessResp{Foreground: &rexProc{PID: 76399, Name: "codex", Cwd: "/tmp/work"}},
		Title:   "cx", Screen: strPtr(""),
	}
	bB := rexScriptBlock{
		BlockID: blkB, WindowIndex: 1, WindowID: "window:wb1", WindowLabel: "b1", PaneIndex: 0,
		Process: &rexProcessResp{Foreground: &rexProc{PID: 75206, Name: "claude", Cwd: "/tmp/b"}},
		Title:   "b1", Screen: strPtr(""),
	}

	dir := t.TempDir()
	put(t, filepath.Join(dir, "ls.json"), `{"sessions":[{"session_id":"`+sessA+`","label":"alpha"},{"session_id":"`+sessB+`","label":"beta"}]}`)
	put(t, filepath.Join(dir, "a1.json"), mustJSON(rexScriptResp{OK: true, SessionID: sessA, Label: "alpha", BlockCount: intPtr(2), Blocks: []rexScriptBlock{bA, bMoveGone}}))
	put(t, filepath.Join(dir, "b1.json"), mustJSON(rexScriptResp{OK: true, SessionID: sessB, Label: "beta", BlockCount: intPtr(1), Blocks: []rexScriptBlock{bB}}))
	put(t, filepath.Join(dir, "a2.json"), mustJSON(rexScriptResp{OK: true, SessionID: sessA, Label: "alpha", BlockCount: intPtr(1), Blocks: []rexScriptBlock{bA}}))
	put(t, filepath.Join(dir, "b2.json"), mustJSON(rexScriptResp{OK: true, SessionID: sessB, Label: "beta", BlockCount: intPtr(2), Blocks: []rexScriptBlock{bB, bMoveLive}}))

	installStatefulRex(t, f, `
case "$2" in
  ls) cat '`+filepath.Join(dir, "ls.json")+`' ;;
  do)
    case "$4:$PASS" in
      "`+sessA+`:1") cat '`+filepath.Join(dir, "a1.json")+`' ;;
      "`+sessB+`:1") cat '`+filepath.Join(dir, "b1.json")+`' ;;
      "`+sessA+`:2") cat '`+filepath.Join(dir, "a2.json")+`' ;;
      "`+sessB+`:2") cat '`+filepath.Join(dir, "b2.json")+`' ;;
      *) exit 1 ;;
    esac ;;
  *) exit 1 ;;
esac`)

	projects, _, live, err := Scan(t.TempDir(), data)
	if err != nil {
		t.Fatalf("Scan failed on moved block: %v", err)
	}
	if !slices.Equal(live, []string{blkA, blkB, blkMove}) {
		t.Fatalf("live = %v, want [%s %s %s]", live, blkA, blkB, blkMove)
	}
	if len(projects) != 2 || projects[1].Session != "beta" || len(projects[1].Agents) != 2 {
		t.Fatalf("projects = %+v", projects)
	}
	foundMoved := false
	for _, a := range projects[1].Agents {
		if a.PaneID == blkMove && a.SessionKey == sessB {
			foundMoved = true
		}
	}
	if !foundMoved {
		t.Fatalf("moved block %s not found in beta: %+v", blkMove, projects[1].Agents)
	}
}

// TestRexFastScanStillGoneOnSecondReadFails verifies that if a block is still
// reported gone on the second read (in script or fallback), Scan fails after
// exactly 2 reads and prunes nothing.
func TestRexFastScanStillGoneOnSecondReadFails(t *testing.T) {
	const goneErr = `stream response "control-3" failed: block not found: ` + rexCodex + ` (status=404 code=not_found)`
	strPtr := func(s string) *string { return &s }
	intPtr := func(n int) *int { return &n }

	t.Run("script_still_gone", func(t *testing.T) {
		f, data := newRexFake(t, "", "")
		if err := agent.WriteStages(filepath.Join(data, "stages"), map[string]agent.Role{
			rexClaude: agent.Orchestrator,
			rexCodex:  agent.Standing,
		}); err != nil {
			t.Fatal(err)
		}
		if err := agent.WriteReport(agent.ReportsDir(data), rexCodex, agent.Report{Task: "keep-me"}); err != nil {
			t.Fatal(err)
		}
		resp, err := json.Marshal(rexScriptResp{
			OK: true, SessionID: rexSess, Label: "proj", BlockCount: intPtr(2),
			Blocks: []rexScriptBlock{
				{
					BlockID: rexClaude, WindowIndex: 1, WindowID: "window:w1", WindowLabel: "w1", PaneIndex: 0,
					Process: &rexProcessResp{Foreground: &rexProc{PID: 75205, Name: "claude", Cwd: "/tmp/work"}},
					Title:   "w1", Screen: strPtr(""),
				},
				{
					BlockID: rexCodex, WindowIndex: 2, WindowID: "window:w2", WindowLabel: "cx", PaneIndex: 0,
					ProcessErr: goneErr,
				},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		respFile := filepath.Join(t.TempDir(), "gone.json")
		put(t, respFile, string(resp))
		td, _ := filepath.Abs("testdata/rex")
		installStatefulRex(t, f, `
case "$2" in
  ls) cat '`+td+`/ls.json' ;;
  do) cat '`+respFile+`' ;;
  *) exit 1 ;;
esac`)

		projects, free, live, err := Scan(t.TempDir(), data)
		if err == nil {
			t.Fatalf("expected Scan error when block is still gone on second read, got projects=%+v live=%v", projects, live)
		}
		if len(projects) != 0 || len(free) != 0 || len(live) != 0 {
			t.Errorf("failed Scan returned partial data: %+v %+v %v", projects, free, live)
		}
		lsCalls := 0
		for _, c := range f.calls("rex") {
			if len(c) >= 2 && c[1] == "ls" {
				lsCalls++
			}
		}
		if lsCalls != 2 {
			t.Errorf("ls calls = %d, want 2", lsCalls)
		}
		if agent.LoadStages(filepath.Join(data, "stages"))[rexCodex] != agent.Standing {
			t.Error("stage was pruned on failed scan")
		}
		if rec := agent.ReadReport(agent.ReportsDir(data), rexCodex); rec == nil || rec.Task != "keep-me" {
			t.Errorf("report was pruned on failed scan: %+v", rec)
		}
	})

	t.Run("legacy_still_gone", func(t *testing.T) {
		f, data := newRexFake(t, "", "")
		td, _ := filepath.Abs("testdata/rex")
		installStatefulRex(t, f, `
case "$2" in
  ls) cat '`+td+`/ls.json' ;;
  do) exit 1 ;;
  session) cat '`+td+`/inspect.json' ;;
  block)
    case "$*" in
      *"call process"*"`+rexClaude+`"*) cat '`+td+`/process-claude.json' ;;
      *"call title"*"`+rexClaude+`"*) cat '`+td+`/title-claude.json' ;;
      *"call process"*"`+rexCodex+`"*)
        echo 'Error: block target "`+rexCodex+`" not found' >&2
        exit 3 ;;
    esac ;;
esac`)

		_, _, live, err := Scan(t.TempDir(), data)
		if err == nil || len(live) != 0 {
			t.Fatalf("expected Scan error when legacy fallback still reports gone on second read, live=%v err=%v", live, err)
		}
		lsCalls := 0
		for _, c := range f.calls("rex") {
			if len(c) >= 2 && c[1] == "ls" {
				lsCalls++
			}
		}
		if lsCalls != 2 {
			t.Errorf("ls calls = %d, want 2", lsCalls)
		}
	})
}

// TestRexFastScanFallback verifies that a failed script or any unreadable script
// answer falls back per session to the legacy commands and produces the same
// board.
func TestRexFastScanFallback(t *testing.T) {
	td, _ := filepath.Abs("testdata/rex")
	const r = "--autostart=false "

	cases := []struct {
		name   string
		doResp string
	}{
		{"script_fails", "!fail"},
		{"invalid_json", "not-json"},
		{"empty_output", ""},
		{"ok_false", `{"ok":false,"error":"session.view failed"}`},
		{"wrong_session_id", `{"ok":true,"session_id":"session:other","label":"proj","block_count":0}`},
		{"missing_block_count", `{"ok":true,"session_id":"` + rexSess + `","label":"proj"}`},
		{"missing_screen", `{"ok":true,"session_id":"` + rexSess + `","label":"proj","block_count":1,"blocks":[{"block_id":"` + rexClaude + `","window_index":1,"process":{"foreground":{"pid":75205,"name":"claude","cwd":"/tmp/work"}},"title":"t"}]}`},
		{"missing_process", `{"ok":true,"session_id":"` + rexSess + `","label":"proj","block_count":1,"blocks":[{"block_id":"` + rexClaude + `","window_index":1,"title":"t","screen":""}]}`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f, data := newRexFake(t, "", "")
			recorded, err := os.ReadFile(filepath.Join(f.dir, "rex.resp"))
			if err != nil {
				t.Fatal(err)
			}
			doLine := r + "do -s " + rexSess + "\t" + tc.doResp
			writeLines(t, filepath.Join(f.dir, "rex.resp"), doLine, strings.TrimSuffix(string(recorded), "\n"))

			projects, free, live, err := Scan(t.TempDir(), data)
			if err != nil {
				t.Fatalf("Scan failed instead of falling back: %v", err)
			}
			if len(projects) != 1 || len(free) != 0 || len(projects[0].Agents) != 2 {
				t.Fatalf("projects = %+v, free = %+v", projects, free)
			}
			if !slices.Equal(live, []string{rexClaude, rexCodex}) {
				t.Errorf("live = %v", live)
			}
			calls := f.calls("rex")
			if !slices.ContainsFunc(calls, func(c []string) bool { return len(c) >= 3 && c[1] == "session" && c[2] == "inspect" }) {
				t.Errorf("expected fallback session inspect in calls: %q", calls)
			}
		})
	}

	t.Run("per_session_fallback_keeps_fast_session_fast", func(t *testing.T) {
		const sess2 = "session:55555555-2222-7333-8444-555555555555"
		const blk2 = "block:66666666-2222-7333-8444-555555555555"
		f, data := newRexFake(t, "", "")
		f.on("rex",
			r+"ls", `{"sessions":[{"session_id":"`+rexSess+`","label":"proj"},{"session_id":"`+sess2+`","label":"proj2"}]}`,
			r+"do -s "+rexSess, "@"+td+"/scan-proj.json",
			r+"do -s "+sess2, "!fail",
			r+"session inspect "+sess2, `{"session_id":"`+sess2+`","label":"proj2","windows":[{"window_id":"window:w2","label":"w2","layers":[{"blocks":[{"block_id":"`+blk2+`","creator_name":"`+rexTerminal+`"}]}]}]}`,
			r+"block call process -s "+sess2+" -b "+blk2, `{"child":{"pid":75206,"name":"claude","cwd":"/tmp/p2"},"foreground":{"pid":75206,"name":"claude","cwd":"/tmp/p2"}}`,
			r+"block call title -s "+sess2+" -b "+blk2, `{"title":"second"}`,
			r+"capture --trim -s "+sess2+" -b "+blk2, "idle",
		)
		projects, _, live, err := Scan(t.TempDir(), data)
		if err != nil {
			t.Fatalf("Scan: %v", err)
		}
		if len(projects) != 2 || !slices.Equal(live, []string{rexClaude, rexCodex, blk2}) {
			t.Fatalf("projects=%+v live=%v", projects, live)
		}
		for _, c := range f.calls("rex") {
			if slices.Contains(c, rexSess) && len(c) >= 2 && c[1] != "do" {
				t.Errorf("fast session %s should not run legacy call: %q", rexSess, c)
			}
		}
	})
}

// TestRexFastScanNonGoneErrorFailsAndPrunesNothing verifies that any block error
// other than "gone" falls back, and when fallback also fails the scan fails and
// callers prune nothing on disk.
func TestRexFastScanNonGoneErrorFailsAndPrunesNothing(t *testing.T) {
	strPtr := func(s string) *string { return &s }
	intPtr := func(n int) *int { return &n }
	cases := []struct {
		name  string
		block rexScriptBlock
	}{
		{
			name: "process_method_not_found",
			block: rexScriptBlock{
				BlockID: rexCodex, WindowIndex: 2, WindowID: "window:w2", WindowLabel: "cx", PaneIndex: 0,
				ProcessErr: `stream response "control-15" failed: method not found: "process" (status=404 code=method_not_found)`,
			},
		},
		{
			name: "title_internal_error",
			block: rexScriptBlock{
				BlockID: rexCodex, WindowIndex: 2, WindowID: "window:w2", WindowLabel: "cx", PaneIndex: 0,
				Process:  &rexProcessResp{Foreground: &rexProc{PID: 76399, Name: "codex", Cwd: "/tmp/work"}},
				TitleErr: "internal server error",
			},
		},
		{
			name: "format_method_not_found",
			block: rexScriptBlock{
				BlockID: rexCodex, WindowIndex: 2, WindowID: "window:w2", WindowLabel: "cx", PaneIndex: 0,
				Process:   &rexProcessResp{Foreground: &rexProc{PID: 76399, Name: "codex", Cwd: "/tmp/work"}},
				Title:     "cx",
				ScreenErr: `stream response "control-16" failed: method not found: "format" (status=404 code=method_not_found)`,
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f, data := newRexFake(t, "", "")
			if err := agent.WriteStages(filepath.Join(data, "stages"), map[string]agent.Role{
				rexClaude: agent.Orchestrator,
				rexCodex:  agent.Standing,
			}); err != nil {
				t.Fatal(err)
			}
			if err := agent.WriteReport(agent.ReportsDir(data), rexCodex, agent.Report{Task: "keep-me"}); err != nil {
				t.Fatal(err)
			}

			resp := rexScriptResp{
				OK: true, SessionID: rexSess, Label: "proj", BlockCount: intPtr(2),
				Blocks: []rexScriptBlock{
					{
						BlockID: rexClaude, WindowIndex: 1, WindowID: "window:w1", WindowLabel: "w1", PaneIndex: 0,
						Process: &rexProcessResp{Foreground: &rexProc{PID: 75205, Name: "claude", Cwd: "/tmp/work"}},
						Title:   "w1", Screen: strPtr(""),
					},
					tc.block,
				},
			}
			raw, err := json.Marshal(resp)
			if err != nil {
				t.Fatal(err)
			}
			respFile := filepath.Join(t.TempDir(), "do.json")
			put(t, respFile, string(raw))
			f.on("rex",
				"--autostart=false ls", "@testdata/rex/ls.json",
				"--autostart=false do -s "+rexSess, "@"+respFile,
				"--autostart=false session inspect", "!fail",
			)

			projects, free, live, err := Scan(t.TempDir(), data)
			if err == nil {
				t.Fatalf("expected Scan error on non-gone failure with failing fallback, got projects=%+v live=%v", projects, live)
			}
			if len(projects) != 0 || len(free) != 0 || len(live) != 0 {
				t.Errorf("failed Scan returned partial data: projects=%+v free=%+v live=%v", projects, free, live)
			}
			// Records on disk are untouched because failed scans never prune.
			stages := agent.LoadStages(filepath.Join(data, "stages"))
			if stages[rexClaude] != agent.Orchestrator || stages[rexCodex] != agent.Standing {
				t.Errorf("stages changed after failed scan: %v", stages)
			}
			if rec := agent.ReadReport(agent.ReportsDir(data), rexCodex); rec == nil || rec.Task != "keep-me" {
				t.Errorf("report changed after failed scan: %+v", rec)
			}
		})
	}
}

func TestIsRexBlockGone(t *testing.T) {
	for _, tc := range []struct {
		msg  string
		want bool
	}{
		{`stream response "control-3" failed: block not found: block:11111111-2222-7333-8444-555555555555 (status=404 code=not_found)`, true},
		{`rex block call: exit status 3: Error: block target "block:11111111-2222-7333-8444-555555555555" not found`, true},
		{`stream response "control-15" failed: method not found: "process" (status=404 code=method_not_found)`, false},
		{`stream response "control-6" failed: session session:11111111-2222-7333-8444-555555555555 not found (status=404 code=session_not_found)`, false},
		{`stream response "control-13" failed: block_id is required (status=400 code=bad_request)`, false},
		{`exit status 1`, false},
		{``, false},
	} {
		if got := isRexBlockGone(tc.msg); got != tc.want {
			t.Errorf("isRexBlockGone(%q) = %v, want %v", tc.msg, got, tc.want)
		}
	}
}

func TestRexFastScanEdgeCases(t *testing.T) {
	// Collapsed single-line Lua must never contain `--` comments, which would
	// comment out the rest of the script after newline removal.
	if strings.Contains(rexScanLua, "--") {
		t.Fatalf("rexScanLua contains Lua comment marker '--'")
	}

	t.Run("exited_terminal_block_and_listPanes_without_screens", func(t *testing.T) {
		f, data := newRexFake(t, "", "")
		const blkExited = "block:77777777-2222-7333-8444-555555555555"
		// Exited block has an empty process object (neither child nor foreground),
		// and listPanes (withScreens=false) accepts blocks with Screen omitted.
		doResp := `{"ok":true,"session_id":"` + rexSess + `","label":"proj","block_count":2,"blocks":[` +
			`{"block_id":"` + rexClaude + `","window_index":1,"window_id":"window:w1","window_label":"w1","pane_index":0,"process":{"foreground":{"pid":75205,"name":"claude","cwd":"/tmp/work"}},"title":"t"},` +
			`{"block_id":"` + blkExited + `","window_index":2,"window_id":"window:w2","window_label":"exited","pane_index":0,"process":{},"title":""}` +
			`]}`
		doFile := filepath.Join(t.TempDir(), "do.json")
		put(t, doFile, doResp)
		f.on("rex",
			"--autostart=false ls", "@testdata/rex/ls.json",
			"--autostart=false do -s "+rexSess, "@"+doFile,
			"--autostart=false session inspect", "!fail",
		)
		panes, err := mux.listPanes()
		if err != nil {
			t.Fatalf("listPanes: %v", err)
		}
		if len(panes) != 2 || panes[0].id != rexClaude || panes[1].id != blkExited || panes[1].pid != "" {
			t.Fatalf("panes = %+v", panes)
		}
		// Same exited block in Scan (with empty screen) stays in live without error.
		doScanResp := strings.ReplaceAll(doResp, `"title":"t"}`, `"title":"t","screen":""}`)
		doScanResp = strings.ReplaceAll(doScanResp, `"title":""}`, `"title":"","screen":""}`)
		put(t, doFile, doScanResp)
		projects, _, live, err := Scan(t.TempDir(), data)
		if err != nil {
			t.Fatalf("Scan with exited block: %v", err)
		}
		if len(projects) != 1 || len(projects[0].Agents) != 1 || !slices.Equal(live, []string{rexClaude, blkExited}) {
			t.Fatalf("projects=%+v live=%v", projects, live)
		}
	})

	t.Run("legacy_fallback_non_gone_process_fails", func(t *testing.T) {
		f, data := newRexFake(t, "", "")
		f.on("rex",
			"--autostart=false ls", "@testdata/rex/ls.json",
			"--autostart=false do -s "+rexSess, "!fail",
			"--autostart=false session inspect "+rexSess, "@testdata/rex/inspect.json",
			"--autostart=false block call process -s "+rexSess+" -b "+rexClaude, "@testdata/rex/process-claude.json",
			"--autostart=false block call title -s "+rexSess+" -b "+rexClaude, "@testdata/rex/title-claude.json",
			"--autostart=false block call process -s "+rexSess+" -b "+rexCodex, "!fail",
		)
		if _, _, _, err := Scan(t.TempDir(), data); err == nil {
			t.Fatal("expected Scan error when legacy process call fails with non-gone error")
		}
	})
}
