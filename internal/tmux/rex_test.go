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
	"strings"
	"testing"
	"time"

	"github.com/Fenho/agent-monitor-go/internal/agent"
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
