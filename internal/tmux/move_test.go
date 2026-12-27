package tmux

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Fenho/agent-monitor-go/internal/agent"
)

// poisonMux panics on any call: Move must not use the backend in use.
type poisonMux struct{ Mux }

// moveSetup is a tmux session "proj" with a Claude orchestrator (%1, under a
// shell), a dispatched Claude worker (%2), a Codex (%3) and a shell (%4), and
// session "other" with a Claude orchestrator (%5). Rex answers for a session
// "proj" created by the move.
type moveSetup struct {
	f                       *fake
	tmuxData, rexData, st   string
	ended                   []string
	watched                 int
	delivering              []string          // backends Deliver was started for
	capture                 map[string]string // pane -> screen
	paneLine                map[string]string // pane -> list-panes line, replacing the default
	rexSessions, failWindow string
}

const (
	moveSess = "session:S"
	idleTail = "> \\n"
)

func newMoveSetup(t *testing.T) *moveSetup {
	f := newFake(t)
	s := &moveSetup{f: f, tmuxData: t.TempDir(), rexData: t.TempDir(), st: t.TempDir(),
		capture: map[string]string{}, paneLine: map[string]string{}, rexSessions: `{"sessions":[]}`}
	claude := filepath.Join(os.Getenv("CLAUDE_CONFIG_DIR"), "sessions")
	_ = os.MkdirAll(claude, 0o755)
	_ = os.MkdirAll(filepath.Join(claude, "..", "projects", "-proj"), 0o755)
	for pid, conv := range map[string]string{"101": "conv-orch", "102": "conv-w1", "105": "conv-other", "301": "conv-w1", "303": "conv-orch"} {
		_ = os.WriteFile(filepath.Join(claude, pid+".json"), []byte(`{"sessionId":"`+conv+`","cwd":"/proj"}`), 0o644)
		_ = os.WriteFile(filepath.Join(claude, "..", "projects", "-proj", conv+".jsonl"), []byte("{}\n"), 0o644)
	}
	f.on("ps",
		"-axo", "100 1 -zsh\\n101 100 claude --model opus\\n102 1 claude --permission-mode auto -n w1 --model opus do the task\\n"+
			"103 1 codex -m gpt -- hello\\n104 1 -zsh\\n105 1 claude\\n301 1 claude\\n302 1 codex\\n303 1 claude\\n",
		"-o pgid=,tpgid=", "7 7")
	writeLines(t, filepath.Join(s.tmuxData, "stages"), "%1=ORCHESTRATOR", "%5=ORCHESTRATOR")
	writeLines(t, filepath.Join(s.tmuxData, "stage-events"), "100 %1 ORCHESTRATOR", "200 %5 ORCHESTRATOR", "50 %2 WORKER")
	_ = agent.WriteReport(agent.ReportsDir(s.tmuxData), "2", agent.Report{Session: "proj", Window: "w1", Task: "w1", CLI: "claude", Dispatched: 50, Pending: agent.PendingWaiting, PendingAt: 7})
	_ = agent.WriteReport(agent.ReportsDir(s.tmuxData), "6", agent.Report{Session: "other", Window: "x", Task: "x"})
	writeLines(t, filepath.Join(s.tmuxData, "resume"), "proj\t1\t0\t%1\tconv-orch\t/proj\t100\tclaude", "proj\t2\t0\t%2\tconv-w1\t/proj\t50\tclaude", "other\t1\t0\t%5\tconv-other\t/o\t1\tclaude")
	writeLines(t, filepath.Join(s.tmuxData, "prompts", "proj-w1-50.md"), "do the task")
	writeLines(t, filepath.Join(s.rexData, "stages"), "block:x=STANDING")
	_ = agent.WriteReport(agent.ReportsDir(s.rexData), "block:y", agent.Report{Task: "y"})
	writeLines(t, filepath.Join(s.st, "2"), "state=done")

	t.Setenv("CODEX_HOME", t.TempDir())
	Use(poisonMux{})
	oldWait, oldPoll, oldSettle, oldRetry, oldEnd, oldAlive, oldWatch, oldArgv := moveWait, movePoll, moveSettle, moveRetry, endAgent, pidAlive, startRexWatch, argvOf
	argvOf = func(_, cmdline string) []string { return strings.Fields(cmdline) } // the fake pids are real ones' too
	moveWait, movePoll, moveSettle, moveRetry = 50*time.Millisecond, time.Millisecond, 0, 0
	endAgent = func(pid string) error { s.ended = append(s.ended, pid); return nil }
	pidAlive = func(pid string) bool { return !slices.Contains(s.ended, pid) }
	startRexWatch = func() { s.watched++ }
	startDeliver = func(backend string) { s.delivering = append(s.delivering, backend) }
	t.Cleanup(func() {
		Use(tmuxMux{})
		moveWait, movePoll, moveSettle, moveRetry, endAgent, pidAlive, startRexWatch, argvOf = oldWait, oldPoll, oldSettle, oldRetry, oldEnd, oldAlive, oldWatch, oldArgv
	})
	return s
}

func writeLines(t *testing.T, path string, lines ...string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// answer sets the fakes' answers; panes are list-panes lines, by id.
func (s *moveSetup) answer(panes ...string) {
	all := map[string]string{
		"%1": "%1\t100\tproj\t1\torch\tzsh\t/proj\t0\tClaude\t1\t1\t",
		"%2": "%2\t102\tproj\t2\tw1\tclaude\t/proj\t0\tClaude\t1\t0\t",
		"%3": "%3\t103\tproj\t3\tcx\tcodex\t/proj\t0\tcodex\t1\t0\t103 thr-1",
		"%4": "%4\t104\tproj\t4\tsh\tzsh\t/proj\t0\tzsh\t1\t0\t",
		"%5": "%5\t105\tother\t1\tmain\tclaude\t/o\t0\tClaude\t0\t1\t",
	}
	var lines []string
	for _, id := range panes {
		if l, ok := s.paneLine[id]; ok {
			all[id] = l
		}
		lines = append(lines, all[id])
	}
	tm := []string{"list-sessions", "$1\\t\\tproj", "list-panes -a", strings.Join(lines, "\\n")}
	for id, scr := range s.capture {
		tm = append(tm, "capture-pane -p -t "+id+" ", scr)
	}
	tm = append(tm, "capture-pane", idleTail, "display-message -p -t %1 #{pane_pid}", "100")
	s.f.on("tmux", tm...)
	r := "--autostart=false "
	rex := []string{r + "ls", s.rexSessions,
		r + "session new proj --window w1", `{"session_id":"` + moveSess + `","initial_windows":[{"window_id":"window:1","block_ids":["block:w1"]}]}`}
	if s.failWindow != "" {
		rex = append(rex, r+"window new "+s.failWindow, "!fail")
	}
	rex = append(rex, r+"window new cx", `{"block_ids":["block:cx"]}`,
		r+"window new orch", `{"block_ids":["block:orch"]}`,
		r+"block call process -s "+moveSess+" -b block:w1", `{"child":{"pid":999},"foreground":{"pid":301}}`,
		r+"block call process -s "+moveSess+" -b block:cx", `{"child":{"pid":999},"foreground":{"pid":302}}`,
		r+"block call process -s "+moveSess+" -b block:orch", `{"child":{"pid":999},"foreground":{"pid":303}}`)
	s.f.on("rex", rex...)
}

// changing says which logged tmux and rex calls change something.
func changing(calls map[string][][]string) []string {
	var out []string
	for cmd, cs := range calls {
		for _, c := range cs {
			line := strings.Join(c, " ")
			read := false
			for _, ok := range []string{"list-panes", "capture-pane", "display-message", "--autostart=false ls", "--autostart=false session inspect", "--autostart=false block ls", "--autostart=false block call process", "--autostart=false block call title"} {
				read = read || strings.HasPrefix(line, ok)
			}
			if !read && cmd != "ps" && cmd != "git" {
				out = append(out, cmd+" "+line)
			}
		}
	}
	return out
}

func (s *moveSetup) calls() map[string][][]string {
	data, _ := os.ReadFile(filepath.Join(s.f.dir, "log"))
	_ = os.Remove(filepath.Join(s.f.dir, "log"))
	m := map[string][][]string{}
	for _, l := range strings.Split(strings.TrimRight(string(data), "\n"), "\n") {
		if a := strings.Split(l, "\x1f"); len(a) > 0 && a[0] != "" {
			m[a[0]] = append(m[a[0]], a[1:])
		}
	}
	return m
}

// tree hashes every file under dirs.
func tree(t *testing.T, dirs ...string) map[string]string {
	m := map[string]string{}
	for _, d := range dirs {
		_ = filepath.WalkDir(d, func(p string, e fs.DirEntry, err error) error {
			if err == nil && !e.IsDir() {
				b, _ := os.ReadFile(p)
				m[p] = fmt.Sprintf("%x", sha256.Sum256(b))
			}
			return nil
		})
	}
	return m
}

func TestMoveDryRunChangesNothing(t *testing.T) {
	s := newMoveSetup(t)
	s.answer("%1", "%2", "%3", "%4", "%5")
	writeLines(t, filepath.Join(s.st, "1"), "state=done", "ts=1") // %1 is visible: a dashboard scan would clear this
	before := tree(t, s.tmuxData, s.rexData, s.st)
	var out bytes.Buffer
	if err := Move(s.tmuxData, s.rexData, s.st, "proj", false, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if ch := changing(s.calls()); len(ch) > 0 {
		t.Errorf("dry run sent changing commands: %q", ch)
	}
	if after := tree(t, s.tmuxData, s.rexData, s.st); !mapsEqual(before, after) {
		t.Errorf("dry run wrote files:\n before %v\n after  %v", before, after)
	}
	if len(s.ended) > 0 {
		t.Errorf("dry run ended %v", s.ended)
	}
	for _, want := range []string{
		"w1 (claude, worker) in /proj, conversation conv-w1: moves",
		"cx (codex, no role) in /proj, conversation thr-1: moves",
		"orch (claude, orchestrator) in /proj, conversation conv-orch: moves",
		"sh.0 (zsh): stays in tmux",
		"a new Rex session named proj",
		"dry run: nothing changed",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}
	if strings.Index(out.String(), "orch (") < strings.Index(out.String(), "cx (") {
		t.Errorf("orchestrator not last:\n%s", out.String())
	}

	// A Claude never typed into has no transcript: it opens fresh.
	_ = os.Remove(filepath.Join(os.Getenv("CLAUDE_CONFIG_DIR"), "projects", "-proj", "conv-orch.jsonl"))
	out.Reset()
	if err := Move(s.tmuxData, s.rexData, s.st, "proj", false, &out); err != nil || !strings.Contains(out.String(), "orch (claude, orchestrator) in /proj, never used: opens a fresh claude: moves") {
		t.Errorf("fresh Claude: %v\n%s", err, out.String())
	}
	if got := resumeLine(agent.KindClaude, "", []string{"--model", "opus"}); got != "claude --model opus" {
		t.Errorf("fresh Claude line = %q", got)
	}
}

func TestMoveBlockedByBusyAgent(t *testing.T) {
	for _, tc := range []struct{ pane, screen, want string }{
		{"%2", "working\\nesc to interrupt\\n", "w1 is working"},
		{"%3", "Would you like to run the following command?\\n", "cx is waiting on a question"},
	} {
		s := newMoveSetup(t)
		s.capture[tc.pane] = tc.screen
		s.answer("%1", "%2", "%3", "%4")
		before := tree(t, s.tmuxData, s.rexData, s.st)
		var out bytes.Buffer
		err := Move(s.tmuxData, s.rexData, s.st, "proj", true, &out)
		if err == nil || !strings.Contains(err.Error(), "nothing moved: "+tc.want) {
			t.Errorf("err = %v, want %q\n%s", err, tc.want, out.String())
		}
		if ch := changing(s.calls()); len(ch) > 0 || len(s.ended) > 0 {
			t.Errorf("blocked move changed %q, ended %v", ch, s.ended)
		}
		if after := tree(t, s.tmuxData, s.rexData, s.st); !mapsEqual(before, after) {
			t.Error("blocked move wrote files")
		}
	}
}

func TestMoveBlockers(t *testing.T) {
	s := newMoveSetup(t)
	s.answer("%1", "%2", "%3")
	_ = os.Remove(filepath.Join(os.Getenv("CLAUDE_CONFIG_DIR"), "sessions", "102.json"))
	s.f.on("ps", "-axo", "100 1 -zsh\\n101 100 claude\\n102 1 claude\\n103 1 codex\\n", "-o pgid=,tpgid= -p 101", "7 8", "-o pgid=,tpgid=", "7 7")
	s.f.on("tmux", "list-panes -a", "%1\t100\tproj\t1\torch\tzsh\t/proj\t0\tClaude\t1\t1\t\\n%2\t102\tproj\t2\tw1\tclaude\t/proj\t0\tClaude\t1\t0\t\\n%3\t103\tproj\t3\tcx\tcodex\t/proj\t0\tcodex\t1\t0\t",
		"capture-pane", idleTail)
	var out bytes.Buffer
	err := Move(s.tmuxData, s.rexData, s.st, "proj", false, &out)
	for _, want := range []string{"orch is not its pane's foreground program", "w1 has no Claude session file", "cx shows no thread id"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("err = %v, want %q", err, want)
		}
	}
}

func TestMoveRefusals(t *testing.T) {
	s := newMoveSetup(t)
	s.rexSessions = `{"sessions":[{"session_id":"session:a","label":"proj"},{"session_id":"session:b","label":"proj"}]}`
	s.answer("%1", "%2")
	if err := Move(s.tmuxData, s.rexData, s.st, "proj", false, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "session:a, session:b") {
		t.Errorf("two Rex sessions named proj: %v", err)
	}
	if err := Move(s.tmuxData, s.rexData, s.st, "nope", false, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), `no tmux session "nope"`) {
		t.Errorf("missing session: %v", err)
	}
	s.f.on("rex", "--autostart=false ls", "!fail")
	if err := Move(s.tmuxData, s.rexData, s.st, "proj", false, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "Rex isn't running") {
		t.Errorf("Rex down: %v", err)
	}
}

func TestMoveSession(t *testing.T) {
	s := newMoveSetup(t)
	s.answer("%1", "%2", "%3", "%4", "%5")
	// A tmux dashboard prunes the worker's report once its agent is gone; a Rex
	// dashboard prunes the records of blocks its last scan didn't see.
	end := endAgent
	endAgent = func(pid string) error {
		switch pid {
		case "102":
			_ = os.Remove(filepath.Join(agent.ReportsDir(s.tmuxData), "2"))
		case "101":
			_ = os.Remove(filepath.Join(agent.ReportsDir(s.rexData), "block:w1"))
			writeLines(t, filepath.Join(s.rexData, "stages"), "block:x=STANDING") // drops block:cx's role
		}
		return end(pid)
	}
	writeLines(t, filepath.Join(s.tmuxData, "stages"), "%1=ORCHESTRATOR", "%3=STANDING", "%5=ORCHESTRATOR")
	otherRole := agent.LoadStages(filepath.Join(s.tmuxData, "stages"))["%5"]
	var out bytes.Buffer
	if err := Move(s.tmuxData, s.rexData, s.st, "proj", true, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if !slices.Equal(s.ended, []string{"102", "103", "101"}) {
		t.Errorf("ended %v, want workers first, orchestrator last", s.ended)
	}
	calls := s.calls()
	var rexNew, tm []string
	for _, c := range calls["rex"] {
		if l := strings.Join(c, " "); strings.Contains(l, " new ") {
			rexNew = append(rexNew, l)
		}
	}
	for _, c := range calls["tmux"] {
		if l := strings.Join(c, " "); !strings.HasPrefix(l, "list-panes") && !strings.HasPrefix(l, "capture-pane") {
			tm = append(tm, l)
		}
	}
	sh := "-- /bin/zsh -ic trap : INT; "
	wantNew := []string{
		"--autostart=false session new proj --window w1 -c /proj --json " + sh + "claude --permission-mode auto --model opus --resume 'conv-w1'",
		"--autostart=false window new cx -s " + moveSess + " -c /proj --focus=false --json " + sh + "codex resume -m gpt -- 'thr-1'",
		"--autostart=false window new orch -s " + moveSess + " -c /proj --focus=false --json " + sh + "claude --model opus --resume 'conv-orch'",
	}
	for i := range wantNew {
		wantNew[i] += `; while [ -n "$(jobs -s)" ]; do fg; done; exec '/bin/zsh' -i`
	}
	if !slices.Equal(rexNew, wantNew) {
		t.Errorf("rex opens:\n got  %q\n want %q", rexNew, wantNew)
	}
	wantTmux := []string{"set-option -p -t %2 remain-on-exit on", "set-option -p -t %3 remain-on-exit on", "set-option -p -t %1 remain-on-exit on"}
	if !slices.Equal(tm, wantTmux) {
		t.Errorf("tmux changes:\n got  %q\n want %q (no kill, no keys)", tm, wantTmux)
	}

	// Records: the moved ones are in Rex under their blocks, gone from tmux;
	// the rest of either backend is as it was.
	rexRoles := agent.LoadStages(filepath.Join(s.rexData, "stages"))
	if rexRoles["block:orch"] != agent.Orchestrator || rexRoles["block:cx"] != agent.Standing || rexRoles["block:x"] != agent.Standing || len(rexRoles) != 3 {
		t.Errorf("Rex roles = %v", rexRoles)
	}
	if got := agent.LoadStages(filepath.Join(s.tmuxData, "stages")); len(got) != 1 || got["%5"] != otherRole {
		t.Errorf("tmux roles = %v", got)
	}
	r := agent.ReadReport(agent.ReportsDir(s.rexData), "block:w1")
	if r == nil || r.Task != "w1" || r.Dispatched != 50 || r.Pending != agent.PendingWaiting || !slices.Equal(s.delivering, []string{"rex"}) || agent.ReadReport(agent.ReportsDir(s.rexData), "block:y") == nil {
		t.Errorf("Rex reports: w1 %+v", r)
	}
	if agent.ReadReport(agent.ReportsDir(s.tmuxData), "2") != nil || agent.ReadReport(agent.ReportsDir(s.tmuxData), "6") == nil {
		t.Error("tmux reports: the moved one should go, the other stay")
	}
	if role, _ := Role(s.rexData, "block:w1"); role != "worker" {
		t.Errorf("moved worker's role = %s", role)
	}
	if role, _ := Role(s.rexData, "block:orch"); role != "orchestrator" {
		t.Errorf("moved orchestrator's role = %s", role)
	}
	rj, tj := filepath.Join(s.rexData, "stage-events"), filepath.Join(s.tmuxData, "stage-events")
	if agent.Started(rj, "block:w1", time.Now()).Unix() != 50 || agent.Started(rj, "block:orch", time.Now()).Unix() != 100 ||
		agent.Started(tj, "%5", time.Now()).Unix() != 200 || agent.Started(tj, "%1", time.Unix(999, 0)).Unix() != 999 {
		t.Error("journal lines did not move, or others changed")
	}
	if b, _ := os.ReadFile(filepath.Join(s.st, "block:w1")); string(b) != "state=done\n" {
		t.Errorf("worker's state file not moved: %q", b)
	}
	if got := agent.ReadKV(filepath.Join(s.rexData, "codex-sessions")); got["block:cx"] != "302 thr-1" || len(got) != 1 {
		t.Errorf("Rex codex binding = %v", got)
	}
	if b, _ := os.ReadFile(filepath.Join(s.tmuxData, "resume")); string(b) != "other\t1\t0\t%5\tconv-other\t/o\t1\tclaude\n" {
		t.Errorf("resume file = %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(s.rexData, "prompts", "session:S-w1-50.md")); string(b) != "do the task\n" {
		t.Errorf("prompt not copied for handoff in Rex: %q", b)
	}
	if s.watched != 1 {
		t.Errorf("Rex watch started %d times", s.watched)
	}
	if !strings.Contains(out.String(), "left in tmux: panes %2 %3 %1, their agents ended") {
		t.Errorf("output:\n%s", out.String())
	}
}

func TestMoveFailureResumesInTmuxAndRerunFinishes(t *testing.T) {
	s := newMoveSetup(t)
	s.failWindow = "orch"
	s.answer("%1", "%2", "%3", "%4")
	var out bytes.Buffer
	err := Move(s.tmuxData, s.rexData, s.st, "proj", true, &out)
	if err == nil || !strings.Contains(err.Error(), "restored orch in tmux (pane %1)") || !strings.Contains(err.Error(), "move proj --yes` again") {
		t.Fatalf("err = %v\n%s", err, out.String())
	}
	var respawn []string
	for _, c := range s.calls()["tmux"] {
		if l := strings.Join(c, " "); strings.HasPrefix(l, "respawn-pane") || strings.HasPrefix(l, "kill") {
			respawn = append(respawn, l)
		}
	}
	if want := []string{"respawn-pane -k -t %1 -c /proj claude --model opus --resume 'conv-orch'"}; !slices.Equal(respawn, want) {
		t.Errorf("tmux: got %q, want %q", respawn, want)
	}
	if !strings.Contains(out.String(), "moved w1") || !strings.Contains(out.String(), "moved cx") {
		t.Errorf("output should say what moved:\n%s", out.String())
	}
	if agent.LoadStages(filepath.Join(s.tmuxData, "stages"))["%1"] != agent.Orchestrator {
		t.Error("the restored orchestrator lost its tmux role")
	}

	// Again: the moved panes are dead in tmux, the orchestrator runs again
	// (pid 101 from its new start), and Rex has the session.
	s.ended = nil
	s.failWindow = ""
	s.rexSessions = `{"sessions":[{"session_id":"` + moveSess + `","label":"proj"}]}`
	s.answer("%1", "%4")
	// Dead panes keep their pids, which other processes may have now: here
	// they still look like agents.
	s.paneLine["%2"] = "%2\t102\tproj\t2\tw1\tclaude\t/proj\t0\tClaude\t1\t0\t\t1"
	s.paneLine["%3"] = "%3\t103\tproj\t3\tcx\tcodex\t/proj\t0\tcodex\t1\t0\t103 thr-1\t1"
	s.answer("%1", "%2", "%3", "%4")
	out.Reset()
	if err := Move(s.tmuxData, s.rexData, s.st, "proj", true, &out); err != nil {
		t.Fatalf("second run: %v\n%s", err, out.String())
	}
	if !slices.Equal(s.ended, []string{"101"}) {
		t.Errorf("second run ended %v", s.ended)
	}
	if !strings.Contains(out.String(), "w1.0 (ended): stays in tmux") {
		t.Errorf("dead pane not listed as ended:\n%s", out.String())
	}
	if agent.LoadStages(filepath.Join(s.rexData, "stages"))["block:orch"] != agent.Orchestrator {
		t.Error("orchestrator role not in Rex after the second run")
	}
}

func TestAgentFlags(t *testing.T) {
	for _, tc := range []struct {
		kind agent.Kind
		cmd  string
		want string
	}{
		{agent.KindClaude, "claude --permission-mode auto -n my task --model opus", "--permission-mode auto"}, // "my" is -n's value, "task" the prompt
		{agent.KindClaude, "claude --permission-mode auto -n w1 --model opus --effort high do it --model x", "--permission-mode auto --model opus --effort high"},
		{agent.KindClaude, "claude --resume abc --dangerously-skip-permissions", "--dangerously-skip-permissions"},
		{agent.KindClaude, "node /x/claude-code/cli.js --model=opus", "'--model=opus'"},
		{agent.KindCodex, `codex -m gpt -c model_reasoning_effort="high" -- prompt`, `-m gpt -c 'model_reasoning_effort="high"'`},
		{agent.KindCodex, "codex resume -m gpt -- id", "-m gpt"},
		{agent.KindCodex, "codex --yolo -p work", "--yolo -p work"},
		{agent.KindClaude, "claude --add-dir ../x -r --permission-mode auto", "--add-dir '../x' --permission-mode auto"},
		{agent.KindAntigravity, "agy --mode auto --model m -i do it", "--mode auto --model m"},
	} {
		if got := strings.Join(agentFlags(tc.kind, strings.Fields(tc.cmd)), " "); got != tc.want {
			t.Errorf("agentFlags(%q) = %q, want %q", tc.cmd, got, tc.want)
		}
	}
}

// Exact argv keeps a value with spaces whole.
func TestAgentFlagsExactArgv(t *testing.T) {
	got := agentFlags(agent.KindAntigravity, []string{"agy", "--settings", `{"trustedWorkspaces":["/My Projects/r"]}`, "-i", "go"})
	if want := []string{"--settings", `'{"trustedWorkspaces":["/My Projects/r"]}'`}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
	if args := argvOf(fmt.Sprint(os.Getpid()), ""); len(args) == 0 || !strings.HasSuffix(args[0], ".test") {
		t.Errorf("argvOf(this test) = %q", args)
	}
}

// A failure in the middle: what moved stays in Rex, the failed agent comes
// back in tmux with the records a tmux dashboard pruned meanwhile, and the
// orchestrator is never touched.
func TestMoveFailureInTheMiddle(t *testing.T) {
	s := newMoveSetup(t)
	writeLines(t, filepath.Join(s.tmuxData, "stages"), "%1=ORCHESTRATOR", "%3=STANDING", "%5=ORCHESTRATOR")
	s.failWindow = "cx"
	s.answer("%1", "%2", "%3", "%4")
	s.f.on("tmux", "list-panes -a", "%1\t100\tproj\t1\torch\tzsh\t/proj\t0\tClaude\t1\t1\t\\n%2\t102\tproj\t2\tw1\tclaude\t/proj\t0\tClaude\t1\t0\t\\n%3\t103\tproj\t3\tcx\tcodex\t/proj\t0\tcodex\t1\t0\t103 thr-1",
		"capture-pane", idleTail, "display-message -p -t %3 #{pane_pid}", "103")
	end := endAgent
	endAgent = func(pid string) error {
		if pid == "103" { // a role change in the tmux dashboard drops panes without an agent
			writeLines(t, filepath.Join(s.tmuxData, "stages"), "%1=ORCHESTRATOR", "%5=ORCHESTRATOR")
		}
		return end(pid)
	}
	var out bytes.Buffer
	err := Move(s.tmuxData, s.rexData, s.st, "proj", true, &out)
	if err == nil || !strings.Contains(err.Error(), "restored cx in tmux (pane %3)") {
		t.Fatalf("err = %v\n%s", err, out.String())
	}
	if !slices.Equal(s.ended, []string{"102", "103"}) {
		t.Errorf("ended %v: the orchestrator must keep running", s.ended)
	}
	if got := agent.LoadStages(filepath.Join(s.tmuxData, "stages")); got["%3"] != agent.Standing || got["%1"] != agent.Orchestrator {
		t.Errorf("tmux roles after the failure = %v", got)
	}
	if agent.ReadReport(agent.ReportsDir(s.rexData), "block:w1") == nil {
		t.Error("the worker that moved lost its record")
	}
}

// Just before an agent ends it is looked at again: one that got busy since
// the scan stops the move with it still running.
func TestMoveLooksAgainBeforeEnding(t *testing.T) {
	s := newMoveSetup(t)
	s.answer("%1", "%2", "%3", "%4")
	end := endAgent
	endAgent = func(pid string) error {
		if pid == "102" {
			s.capture["%1"] = "working\\nesc to interrupt\\n"
			s.answer("%1", "%2", "%3", "%4")
		}
		return end(pid)
	}
	err := Move(s.tmuxData, s.rexData, s.st, "proj", true, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "orch got busy since the scan") {
		t.Fatalf("err = %v", err)
	}
	if !slices.Equal(s.ended, []string{"102", "103"}) {
		t.Errorf("ended %v", s.ended)
	}
	for _, c := range s.calls()["tmux"] {
		if strings.Join(c, " ") == "set-option -p -t %1 remain-on-exit on" {
			t.Error("the busy orchestrator's pane was changed")
		}
	}
}

// A Codex that shows its thread id but whose id isn't in the session index:
// fresh only when Codex never wrote a rollout for it.
func TestMoveCodexWithoutIndexedID(t *testing.T) {
	s := newMoveSetup(t)
	s.paneLine["%3"] = "%3\t103\tproj\t3\tcx\tcodex\t/proj\t0\taaaaaaaa-bbbb-cccc-dddd-eeeee... | proj\t1\t0\t"
	s.answer("%1", "%2", "%3")
	var out bytes.Buffer
	if err := Move(s.tmuxData, s.rexData, s.st, "proj", false, &out); err != nil || !strings.Contains(out.String(), "cx (codex, no role) in /proj, never used: opens a fresh codex") {
		t.Errorf("never-used Codex: %v\n%s", err, out.String())
	}
	writeLines(t, filepath.Join(os.Getenv("CODEX_HOME"), "sessions", "2026", "01", "01", "rollout-2026-01-01T00-00-00-aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee.jsonl"), "{}")
	if err := Move(s.tmuxData, s.rexData, s.st, "proj", false, &out); err == nil || !strings.Contains(err.Error(), "cx has a conversation agent-monitor can't name") {
		t.Errorf("used Codex without an id: %v", err)
	}
}

func TestMoveFailedStartClosesShellAndRestoresTmux(t *testing.T) {
	s := newMoveSetup(t)
	s.answer("%2")
	s.f.on("rex", "--autostart=false ls", s.rexSessions, "--autostart=false session new", `{"session_id":"`+moveSess+`","initial_windows":[{"block_ids":["block:w1"]}]}`, "--autostart=false block call process", `{"child":{"pid":301},"foreground":{"pid":104,"name":"zsh"}}`)
	s.f.on("tmux", "list-panes -a", "%2\t102\tproj\t2\tw1\tclaude\t/proj\t0\tClaude\t1\t0\t", "capture-pane", idleTail, "display-message -p -t %2 #{pane_pid}", "102")
	err := Move(s.tmuxData, s.rexData, s.st, "proj", true, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "restored w1 in tmux") {
		t.Fatalf("move: %v", err)
	}
	calls := s.calls()
	if !slices.ContainsFunc(calls["rex"], func(c []string) bool {
		return strings.Join(c, " ") == "--autostart=false block close -s "+moveSess+" block:w1"
	}) || !slices.ContainsFunc(calls["tmux"], func(c []string) bool { return slices.Contains(c, "respawn-pane") }) {
		t.Fatalf("calls: %v", calls)
	}
}

func TestMoveTransfersProgress(t *testing.T) {
	s := newMoveSetup(t)
	s.answer("%1", "%2", "%4")
	if err := agent.WithProgress(s.tmuxData, func(b *agent.Book) error {
		_, err := b.Save("", agent.Progress{Name: "proj", Goal: "Publish", Milestones: []agent.Milestone{{Text: "Index"}}})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := Move(s.tmuxData, s.rexData, s.st, "proj", true, &out); err != nil {
		t.Fatal(err, out.String())
	}
	if err := agent.WithProgress(s.tmuxData, func(b *agent.Book) error {
		p := b.Notes[b.Resolve("proj", moveSess, nil)]
		if p.Goal != "Publish" || len(p.Milestones) != 1 || p.Milestones[0].Text != "Index" || b.Resolve("proj", "", nil) != "" {
			t.Fatal(p)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestMoveProgressConflictLeavesAgentsAlone(t *testing.T) {
	s := newMoveSetup(t)
	s.rexSessions = `{"sessions":[{"session_id":"` + moveSess + `","label":"proj"}]}`
	s.answer("%1", "%2", "%4")
	if err := agent.WithProgress(s.tmuxData, func(b *agent.Book) error {
		for _, key := range []string{"", moveSess} {
			if _, err := b.Save("", agent.Progress{Name: "proj", RexID: key, Goal: "Publish"}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := Move(s.tmuxData, s.rexData, s.st, "proj", true, &out); err == nil || !strings.Contains(err.Error(), "progress") || len(s.ended) != 0 {
		t.Fatal(err, out.String(), s.ended)
	}
}
