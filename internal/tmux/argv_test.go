package tmux

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Fenho/agent-monitor-go/internal/agent"
	"github.com/Fenho/agent-monitor-go/internal/state"
)

// These tests pin the exact tmux commands each workflow sends, with a fake
// tmux (and ps) on PATH. They were written before the Rex backend and must
// pass unchanged after it.

const fakeScript = `#!/bin/sh
n=$(basename "$0")
l=$n; for a in "$@"; do l="$l$(printf '\037')$a"; done
while ! mkdir "$FAKE_DIR/log.lock" 2>/dev/null; do :; done
printf '%s\n' "$l" >> "$FAKE_DIR/log"
rmdir "$FAKE_DIR/log.lock"
case "$n $*" in "rex "*" send -s "*) cat >> "$FAKE_DIR/stdin";; esac
[ -f "$FAKE_DIR/$n.resp" ] || exit 0
while IFS= read -r line; do
  pre=${line%%	*}; out=${line#*	}
  case "$*" in "$pre"*)
    [ "$out" = "!fail" ] && exit 1
    case "$out" in @*) cat "${out#@}"; exit 0;; esac
    printf '%b' "$out"; exit 0;;
  esac
done < "$FAKE_DIR/$n.resp"
exit 0
`

type fake struct {
	t   *testing.T
	dir string
}

// newFake puts fake tmux, ps and rex on PATH. Each answers the first response line
// whose prefix starts its space-joined arguments ("!fail" exits 1, "@<file>"
// prints the file), else prints nothing; every call is logged, and what
// rex send reads goes to FAKE_DIR/stdin.
func newFake(t *testing.T) *fake {
	dir := t.TempDir()
	for _, n := range []string{"tmux", "ps", "rex"} {
		if err := os.WriteFile(filepath.Join(dir, n), []byte(fakeScript), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("FAKE_DIR", dir)
	t.Setenv("PATH", dir+":/usr/bin:/bin")
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir()) // no background jobs
	t.Setenv("TMUX_PANE", "")
	t.Setenv("CODEX_THREAD_ID", "")
	t.Setenv("REX_BIN_DIR", dir)
	t.Setenv("AGENT_MONITOR_REX_SOCKET", "")
	t.Setenv("SHELL", "/bin/zsh")
	old := submitDelay
	submitDelay = 0
	oldDeliver := startDeliver
	startDeliver = func(string) {}
	t.Cleanup(func() { submitDelay, startDeliver = old, oldDeliver })
	return &fake{t, dir}
}

// on sets cmd's responses: prefix, output pairs.
func (f *fake) on(cmd string, pairs ...string) {
	var b strings.Builder
	for i := 0; i+1 < len(pairs); i += 2 {
		b.WriteString(pairs[i] + "\t" + pairs[i+1] + "\n")
	}
	if err := os.WriteFile(filepath.Join(f.dir, cmd+".resp"), []byte(b.String()), 0o644); err != nil {
		f.t.Fatal(err)
	}
}

// calls returns the logged calls of cmd, each as its argv, and clears the log.
func (f *fake) calls(cmd string) [][]string {
	data, _ := os.ReadFile(filepath.Join(f.dir, "log"))
	_ = os.Remove(filepath.Join(f.dir, "log"))
	var out [][]string
	for _, l := range strings.Split(strings.TrimRight(string(data), "\n"), "\n") {
		if a := strings.Split(l, "\x1f"); a[0] == cmd {
			out = append(out, a[1:])
		}
	}
	return out
}

func (f *fake) want(cmd string, want [][]string, sorted bool) {
	f.t.Helper()
	got := f.calls(cmd)
	key := func(a []string) string { return strings.Join(a, "\x1f") }
	if sorted {
		slices.SortFunc(got, func(a, b []string) int { return strings.Compare(key(a), key(b)) })
		slices.SortFunc(want, func(a, b []string) int { return strings.Compare(key(a), key(b)) })
	}
	if !slices.EqualFunc(got, want, slices.Equal) {
		f.t.Errorf("%s calls:\n got  %q\n want %q", cmd, got, want)
	}
}

func a(s ...string) []string { return s }

func TestTmuxArgvDispatch(t *testing.T) {
	f := newFake(t)
	data, dir := t.TempDir(), t.TempDir()
	f.on("tmux",
		"display-message -p -t %1 #{session_name}", "proj",
		"list-panes -s -t =proj", "%1\\n%2",
		"list-windows", "main\\nother",
		"new-window", "%9")
	out, err := Dispatch(data, "%1", "fix-it", dir, "do it", Worker{CLI: "claude", Model: "opus"})
	if err != nil {
		t.Fatal(err)
	}
	prompts, _ := filepath.Glob(filepath.Join(data, "prompts", "proj-fix-it-*.md"))
	if len(prompts) != 1 {
		t.Fatalf("prompts: %v", prompts)
	}
	f.want("tmux", [][]string{
		a("display-message", "-p", "-t", "%1", "#{session_name}"),
		a("list-panes", "-s", "-t", "=proj", "-F", "#{pane_id}"),
		a("list-windows", "-t", "=proj", "-F", "#{window_name}"),
		a("new-window", "-d", "-P", "-F", "#{pane_id}", "-t", "=proj:", "-n", "fix-it", "-c", dir,
			`claude --permission-mode auto -n 'fix-it' --model opus "$(cat '`+prompts[0]+`')"`),
	}, false)
	if r := agent.ReadReport(agent.ReportsDir(data), "9"); r == nil || r.Session != "proj" || r.Task != "fix-it" {
		t.Errorf("record = %+v", r)
	}
	if agent.LoadStages(filepath.Join(data, "stages"))["%1"] != agent.Orchestrator {
		t.Error("caller not marked orchestrator")
	}
	if !strings.Contains(out, "proj:fix-it (%9)") {
		t.Errorf("out = %q", out)
	}
}

func TestTmuxArgvReport(t *testing.T) {
	f := newFake(t)
	data := t.TempDir()
	_ = agent.WriteStages(filepath.Join(data, "stages"), map[string]agent.Role{"%1": agent.Orchestrator})
	f.on("tmux",
		"display-message -p -t %2", "proj\\tw1",
		"list-panes -s -t =proj", "%1\\n%2")
	if _, err := Report(data, "%2", "done", "ok; $(rm -rf x) `y`"); err != nil {
		t.Fatal(err)
	}
	f.want("tmux", [][]string{
		a("display-message", "-p", "-t", "%2", "#{session_name}\t#{window_name}"),
		a("list-panes", "-s", "-t", "=proj", "-F", "#{pane_id}"),
	}, false)
	if r := agent.ReadReport(agent.ReportsDir(data), "2"); r == nil || r.Status != "done" || r.Rounds != 1 || r.Pending != agent.PendingWaiting {
		t.Errorf("record = %+v", r)
	}

	screen := filepath.Join(t.TempDir(), "screen")
	put(t, screen, claudeScreen("[report] w1 done: ok; $(rm -rf x) `y`", claudeFoot))
	f.on("tmux",
		"display-message -p -t %1 #{pane_tty}", "/dev/ttys001",
		"display-message -p -t %1 #{pane_in_mode}", "0",
		"capture-pane -e", "@"+screen)
	f.on("ps", "-o pid=,pgid=,tpgid=,command= -t ttys001", "100 100 101 -zsh\\n101 101 101 claude\\n")
	d := newDeliverer(t.TempDir(), data)
	if err := d.send("2", "%1", "101", ""); err != nil {
		t.Fatal(err)
	}
	f.want("tmux", [][]string{
		a("send-keys", "-t", "%1", "-l", "[report] w1 done: ok; $(rm -rf x) `y`"),
		a("display-message", "-p", "-t", "%1", "#{pane_tty}"),
		a("display-message", "-p", "-t", "%1", "#{pane_in_mode}"),
		a("capture-pane", "-e", "-p", "-t", "%1"),
		a("display-message", "-p", "-t", "%1", "#{pane_tty}"),
		a("display-message", "-p", "-t", "%1", "#{pane_in_mode}"),
		a("capture-pane", "-e", "-p", "-t", "%1"),
		a("send-keys", "-t", "%1", "Enter"),
		a("display-message", "-p", "-t", "%1", "#{pane_tty}"),
		a("display-message", "-p", "-t", "%1", "#{pane_in_mode}"),
		a("capture-pane", "-e", "-p", "-t", "%1"),
	}, false)
	// This screen never lets go of the line, so it isn't known to be in.
	if r := agent.ReadReport(agent.ReportsDir(data), "2"); r.Pending != agent.PendingTyping || r.Entered != "101" {
		t.Errorf("pending = %q", r.Pending)
	}
}

func TestTmuxArgvHandoff(t *testing.T) {
	f := newFake(t)
	data, dir := t.TempDir(), t.TempDir()
	_ = agent.WriteReport(agent.ReportsDir(data), "2", agent.Report{Task: "w1", CLI: "claude", Status: "blocked", Pending: agent.PendingWaiting, PendingAt: 5})
	_ = os.MkdirAll(filepath.Join(data, "prompts"), 0o755)
	_ = os.WriteFile(filepath.Join(data, "prompts", "proj-w1-1.md"), []byte("the task\n\n"+workerProtocol("/am", "w1", "")), 0o644)
	f.on("tmux",
		"display-message -p -t %1", "proj",
		"list-panes -t =proj:=w1", "%2\\t"+dir)
	if _, err := Handoff(data, "%1", "w1", Worker{CLI: "codex"}); err != nil {
		t.Fatal(err)
	}
	prompts, _ := filepath.Glob(filepath.Join(data, "prompts", "proj-w1-*.md"))
	slices.Sort(prompts)
	f.want("tmux", [][]string{
		a("display-message", "-p", "-t", "%1", "#{session_name}"),
		a("list-panes", "-t", "=proj:=w1", "-F", "#{pane_id}\t#{pane_current_path}"),
		a("respawn-pane", "-k", "-t", "%2", "-c", dir, `codex -- "$(cat '`+prompts[len(prompts)-1]+`')"`),
	}, false)
	if r := agent.ReadReport(agent.ReportsDir(data), "2"); r == nil || r.CLI != "claude→codex" || r.Status != "" || r.Pending != "" { // no stale report after a handoff
		t.Errorf("record = %+v", r)
	}
}

func TestTmuxArgvWatch(t *testing.T) {
	f := newFake(t)
	data := t.TempDir()
	f.on("tmux", "list-sessions", "!fail")
	if err := Watch(t.TempDir(), data, time.Millisecond); err != nil {
		t.Fatal(err)
	}
	f.want("tmux", [][]string{a("list-sessions")}, false)
}

func TestTmuxArgvSaveRestore(t *testing.T) {
	f := newFake(t)
	data, cwd := t.TempDir(), t.TempDir()
	cfg := os.Getenv("CLAUDE_CONFIG_DIR")
	_ = os.MkdirAll(filepath.Join(cfg, "sessions"), 0o755)
	_ = os.WriteFile(filepath.Join(cfg, "sessions", "101.json"), []byte(`{"sessionId":"sid1","cwd":"`+cwd+`","startedAt":1700000000000}`), 0o644)
	f.on("tmux", "list-panes -a", "%3\\t100\\tproj\\t1\\tw1\\tzsh\\t"+cwd+"\\t0\\ttitle\\t1\\t1\\t\\n")
	f.on("ps", "-axo", "100 1 -zsh\\n101 100 claude\\n")
	n, err := Save(filepath.Join(data, "resume"), filepath.Join(data, "stage-events"))
	if err != nil || n != 1 {
		t.Fatalf("Save = %d, %v", n, err)
	}
	f.want("tmux", [][]string{
		a("list-panes", "-a", "-F", paneFormat),
		a("capture-pane", "-p", "-t", "%3", "-S", "-20"),
	}, true)

	f.on("tmux", "list-panes -a", "%7\\t200\\tproj\\t1\\tw1\\tzsh\\t/\\t0\\t\\t1\\t1\\t\\n")
	f.on("ps", "-axo", "200 1 -zsh\\n")
	if n, err := Restore(filepath.Join(data, "resume"), filepath.Join(data, "stages"), filepath.Join(data, "stage-events"), agent.ReportsDir(data)); err != nil || n != 1 {
		t.Fatalf("Restore = %d, %v", n, err)
	}
	f.want("tmux", [][]string{
		a("list-panes", "-a", "-F", paneFormat),
		a("send-keys", "-t", "%7", "cd '"+cwd+"' && claude --resume 'sid1'", "Enter"),
	}, false)
}

func TestTmuxArgvSeenJumpAttach(t *testing.T) {
	f := newFake(t)
	stateDir := t.TempDir()

	RememberPane("%3")
	got := f.calls("tmux")
	if len(got) != 1 || !slices.Equal(got[0][:5], a("set-option", "-p", "-t", "%3", "@agent-monitor-last-seen")) || len(got[0]) != 6 {
		t.Errorf("RememberPane: %q", got)
	}

	_ = state.Write(stateDir, "3", state.Done, time.Now())
	f.on("tmux", "list-panes -t %3", "%3\\t100\\n%4\\t101")
	if err := MarkWindowSeen(stateDir, "%3"); err != nil {
		t.Fatal(err)
	}
	f.want("tmux", [][]string{a("list-panes", "-t", "%3", "-F", "#{pane_id}\t#{pane_pid}")}, false)

	if err := Jump("%3"); err != nil {
		t.Fatal(err)
	}
	if err := Jump("=proj:^.{top-left}"); err != nil {
		t.Fatal(err)
	}
	f.want("tmux", [][]string{
		a("switch-client", "-t", "%3"), a("select-window", "-t", "%3"), a("select-pane", "-t", "%3"),
		a("switch-client", "-t", "=proj:^.{top-left}"), a("select-window", "-t", "=proj:^.{top-left}"), a("select-pane", "-t", "=proj:^.{top-left}"),
	}, false)

	f.on("tmux", "new-window", "%8")
	if _, err := OpenClaudeBackground(agent.Agent{Session: "proj", Path: "/w", SessionID: "sid", JobID: "abcd1234"}); err != nil {
		t.Fatal(err)
	}
	if err := KillPane("%8"); err != nil {
		t.Fatal(err)
	}
	f.want("tmux", [][]string{
		a("new-window", "-d", "-P", "-F", "#{pane_id}", "-t", "=proj:", "-n", "claude-bg", "-c", "/w", "claude", "attach", "abcd1234"),
		a("switch-client", "-t", "%8"), a("select-window", "-t", "%8"), a("select-pane", "-t", "%8"),
		a("kill-pane", "-t", "%8"),
	}, false)

	t.Setenv("TMUX_PANE", "%3")
	f.on("tmux", "list-panes -a", "%3 5\\n%4 9\\n%5 ")
	if h := FocusHistory(); !slices.Equal(h, a("%3", "%4")) {
		t.Errorf("FocusHistory = %q", h)
	}
	got = f.calls("tmux")
	if len(got) != 2 || got[0][0] != "set-option" || !slices.Equal(got[1], a("list-panes", "-a", "-F", "#{pane_id} #{@agent-monitor-last-seen}")) {
		t.Errorf("FocusHistory calls: %q", got)
	}

	f.on("tmux", "display-message", "1\\t1")
	if !PaneVisible("%3") {
		t.Error("PaneVisible = false")
	}
	f.want("tmux", [][]string{a("display-message", "-p", "-t", "%3", "#{session_attached}\t#{window_active}")}, false)

	t.Setenv("CODEX_THREAD_ID", "01a20000-2222-7333-8444-555555555555")
	f.on("tmux", "list-panes -a", "%1\\t0\\t\\tzsh\\n%6\\t0\\t\\t01a20000-2222-7333-8444-55555... | x", "display-message", "/dev/tty1")
	f.on("ps", "-o", "101 101 101 codex")
	if p, err := CallerPane(); err != nil || p != "%6" {
		t.Errorf("CallerPane = %q, %v", p, err)
	}
	f.want("tmux", [][]string{a("list-panes", "-a", "-F", "#{pane_id}\t#{pane_dead}\t#{@agent-monitor-codex-session}\t#{pane_title}"), a("display-message", "-p", "-t", "%6", "#{pane_tty}")}, false)

	f.on("tmux", "display-message -p -t %6 #{pane_pid}", "300")
	f.on("ps", "-axo", "300 1 -zsh\\n301 300 codex\\n")
	if err := rememberCodexSession("%6", "thr"); err != nil {
		t.Fatal(err)
	}
	f.want("tmux", [][]string{
		a("display-message", "-p", "-t", "%6", "#{pane_pid}"),
		a("set-option", "-p", "-t", "%6", "@agent-monitor-codex-session", "301 thr"),
	}, false)
}
