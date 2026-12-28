package tmux

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/Fenho/agent-monitor-go/internal/agent"
)

// rexMux runs agent-monitor under Rex by calling the rex CLI. A pane is a
// terminal block, named by its full block id; a session key is a session id.
// Per-pane values (last seen, codex session) live in files in dataDir.
type rexMux struct {
	withoutTerminal   *[]agent.Project // optional dashboard snapshot, local to one scan
	dataDir, stateDir string
	from, client      string // the dashboard's own block and the app that opened it
}

// NewRex is the Rex backend. from and client are the block and app the
// dashboard was opened from (empty for the CLI).
func NewRex(dataDir, stateDir, from, client string) Mux {
	return rexMux{dataDir: dataDir, stateDir: stateDir, from: from, client: client}
}

// errNotAgent: the pane runs no agent CLI, so typed text would reach a shell.
var errNotAgent = errors.New("no agent runs there")

const rexTerminal = "com.superlogical.terminal"

// rexBin finds the rex CLI. A Codex daemon started outside Rex has neither
// REX_BIN_DIR nor rex on its PATH.
func rexBin() string {
	if d := os.Getenv("REX_BIN_DIR"); d != "" {
		if p := filepath.Join(d, "rex"); fileExists(p) {
			return p
		}
	}
	if p, err := exec.LookPath("rex"); err == nil {
		return p
	}
	return filepath.Join(os.Getenv("HOME"), "Library", "Application Support", "com.superlogical.rex",
		"RexServer", "Versions", "Current", "Rex Server.app", "Contents", "MacOS", "rex")
}

func fileExists(p string) bool { _, err := os.Stat(p); return err == nil }

// rexOut runs rex and returns its trimmed stdout, with stderr in the error. It
// never starts a server, and AGENT_MONITOR_REX_SOCKET (for tests) picks one.
func rexOut(stdin string, args ...string) (string, error) {
	pre := []string{"--autostart=false"}
	if s := os.Getenv("AGENT_MONITOR_REX_SOCKET"); s != "" {
		pre = append(pre, "-S", s)
	}
	cmd := exec.Command(rexBin(), append(pre, args...)...)
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	out, err := cmd.Output()
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok && len(ee.Stderr) > 0 {
			err = fmt.Errorf("%w: %s", err, strings.TrimSpace(string(ee.Stderr)))
		}
		return "", fmt.Errorf("rex %s: %w", strings.Join(args[:min(2, len(args))], " "), err)
	}
	return strings.TrimSpace(string(out)), nil
}

func rexJSON(v any, args ...string) error {
	out, err := rexOut("", args...)
	if err != nil {
		return err
	}
	if err := json.Unmarshal([]byte(out), v); err != nil {
		return fmt.Errorf("rex %s: %w", args[0], err)
	}
	return nil
}

type rexBlock struct {
	ID      string `json:"block_id"`
	Creator string `json:"creator_name"`
}

type rexSession struct {
	ID      string `json:"session_id"`
	Label   string `json:"label"`
	Windows []struct {
		ID     string `json:"window_id"`
		Label  string `json:"label"`
		Layers []struct {
			Blocks []rexBlock `json:"blocks"`
		} `json:"layers"`
	} `json:"windows"`
}

// panes lists a session's terminal blocks, in layout order: the tiled layer,
// then floating ones. Window and pane indexes count from 1 and 0, as tmux does
// by default. pid, path and title are filled in later.
func (s rexSession) panes() []pane {
	var ps []pane
	for wi, w := range s.Windows {
		n := 0
		for _, l := range w.Layers {
			for _, b := range l.Blocks {
				if b.Creator != rexTerminal {
					continue
				}
				ps = append(ps, pane{id: b.ID, session: s.Label, sessionKey: s.ID,
					windowIndex: strconv.Itoa(wi + 1), windowID: w.ID, windowName: w.Label, paneIndex: strconv.Itoa(n)})
				n++
			}
		}
	}
	return ps
}

func inspectSession(key string) (rexSession, error) {
	var s rexSession
	err := rexJSON(&s, "session", "inspect", key, "--json")
	return s, err
}

type rexProc struct {
	PID  int    `json:"pid"`
	Name string `json:"name"`
	Cwd  string `json:"cwd"`
}

// process is what runs in a block: the program Rex started, and the one in the
// foreground (e.g. what a shell runs). A block whose program exited has neither.
func process(id string) (child, fg rexProc, err error) {
	var p struct {
		Child      *rexProc `json:"child"`
		Foreground *rexProc `json:"foreground"`
	}
	if err := blockJSON(&p, id, "block", "call", "process"); err != nil {
		return child, fg, err
	}
	if p.Child != nil {
		child = *p.Child
	}
	if p.Foreground != nil {
		fg = *p.Foreground
	}
	return child, fg, nil
}

func (p rexProc) pid() string {
	if p.PID == 0 {
		return ""
	}
	return strconv.Itoa(p.PID)
}

func (r rexMux) Name() string { return "rex" }

// listPanes fails unless every session could be read: callers prune the
// records of panes it doesn't list.
// ponytail: three rex calls per block on each refresh; batch them if refresh gets slow.
func (r rexMux) listPanes() ([]pane, error) {
	var ls struct{ Sessions []rexSession }
	if err := rexJSON(&ls, "ls", "--json"); err != nil {
		return nil, err
	}
	sessions := make([]rexSession, len(ls.Sessions))
	errs := make([]error, len(ls.Sessions))
	var wg sync.WaitGroup
	for i, s := range ls.Sessions {
		wg.Add(1)
		go func() { defer wg.Done(); sessions[i], errs[i] = inspectSession(s.ID) }()
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	var panes []pane
	for _, s := range sessions {
		blocks := s.panes()
		if len(blocks) == 0 && r.withoutTerminal != nil {
			*r.withoutTerminal = append(*r.withoutTerminal, agent.Project{Session: s.Label, SessionKey: s.ID})
		}
		panes = append(panes, blocks...)
	}
	sessionsMu.Lock()
	for _, p := range panes {
		sessionOf[p.id] = p.sessionKey
	}
	sessionsMu.Unlock()
	codex := agent.ReadKV(r.optFile("codex-session"))
	errs = make([]error, len(panes))
	for i := range panes {
		wg.Add(1)
		go func(p *pane) {
			defer wg.Done()
			child, fg, err := process(p.id)
			if err != nil {
				errs[i] = err
				return
			}
			if fg.Name == "codex" || fg.Name == "agy" {
				if owner, ok := foregroundIdentity(fg.PID); ok && owner.name == fg.Name {
					p.owner = owner
				}
			}
			p.pid, p.command, p.path = fg.pid(), fg.Name, fg.Cwd
			if p.path == "" {
				p.path = child.Cwd
			}
			var t struct{ Title string }
			_ = blockJSON(&t, p.id, "block", "call", "title")
			p.title = t.Title
			p.codexSession = codex[p.id]
		}(&panes[i])
	}
	wg.Wait()
	return panes, errors.Join(errs...)
}

// capture is the end of a block's screen. Rex has no line range, so it sends
// the whole scrollback.
// ponytail: up to 64 MiB a block per refresh in theory; a long agent session is a few MB.
func (r rexMux) capture(id string) string {
	out, _ := blockOut("", id, "capture", "--trim")
	lines := strings.Split(out, "\n")
	return strings.Join(lines[max(0, len(lines)-60):], "\n") + "\n"
}

func (r rexMux) captureStyled(id string) string {
	out, _ := blockOut("", id, "capture", "--format", "vt", "--trim")
	return out
}

func (r rexMux) front(id string) (string, string, error) {
	pid, err := r.panePID(id)
	if err != nil {
		return "", "", err
	}
	return pid, snapshotProcs().cmd[pid], nil
}

// From inside a Rex terminal, rex finds a block given with -b only in that
// terminal's own session, unless -s names the block's session too (even
// `block inspect`). So every block call goes through blockOut.
var (
	sessionsMu sync.Mutex
	sessionOf  = map[string]string{} // block id -> session id, filled by listPanes and blockSession
)

// blockSession is the session id of block id: cached, else from `rex ls`
// and `rex block ls -s` of each session.
func blockSession(id string) (string, error) {
	sessionsMu.Lock()
	key, ok := sessionOf[id]
	sessionsMu.Unlock()
	if ok {
		return key, nil
	}
	var ls struct{ Sessions []rexSession }
	if err := rexJSON(&ls, "ls", "--json"); err != nil {
		return "", err
	}
	for _, s := range ls.Sessions {
		var bl struct{ Blocks []rexBlock }
		if rexJSON(&bl, "block", "ls", "-s", s.ID, "--json") != nil {
			continue
		}
		sessionsMu.Lock()
		for _, b := range bl.Blocks {
			sessionOf[b.ID] = s.ID
		}
		sessionsMu.Unlock()
		for _, b := range bl.Blocks {
			if b.ID == id {
				return s.ID, nil
			}
		}
	}
	return "", fmt.Errorf("no Rex block %s", id)
}

// blockOut runs `rex <args...> -s <id's session> -b <id>`.
func blockOut(stdin, id string, args ...string) (string, error) {
	key, err := blockSession(id)
	if err != nil {
		return "", err
	}
	return rexOut(stdin, slices.Concat(args, []string{"-s", key, "-b", id})...)
}

func blockJSON(v any, id string, args ...string) error {
	out, err := blockOut("", id, args...)
	if err != nil {
		return err
	}
	if err := json.Unmarshal([]byte(out), v); err != nil {
		return fmt.Errorf("rex %s: %w", args[0], err)
	}
	return nil
}

func (r rexMux) sessionOf(id string) (string, string, error) {
	key, name, _, err := r.locate(id)
	return key, name, err
}

func (r rexMux) locate(id string) (string, string, string, error) {
	key, err := blockSession(id)
	if err != nil {
		return "", "", "", err
	}
	s, err := inspectSession(key)
	if err != nil {
		return "", "", "", err
	}
	for _, p := range s.panes() {
		if p.id == id {
			return key, s.Label, p.windowName, nil
		}
	}
	return key, s.Label, "", nil
}

func (r rexMux) sessionPanes(key string) ([]string, error) {
	var ls struct{ Blocks []rexBlock }
	if err := rexJSON(&ls, "block", "ls", "-s", key, "--json"); err != nil {
		return nil, err
	}
	var ids []string
	for _, b := range ls.Blocks {
		ids = append(ids, b.ID)
	}
	return ids, nil
}

func (r rexMux) windowNames(key string) ([]string, error) {
	s, err := inspectSession(key)
	var names []string
	for _, w := range s.Windows {
		names = append(names, w.Label)
	}
	return names, err
}

func (r rexMux) findWindow(key, name string) (string, string, error) {
	s, err := inspectSession(key)
	if err != nil {
		return "", "", err
	}
	for _, p := range s.panes() {
		if p.windowName == name {
			child, fg, err := process(p.id)
			return p.id, cmp.Or(fg.Cwd, child.Cwd), err
		}
	}
	return "", "", fmt.Errorf("no window %q", name)
}

// A live block can be just the shell. Verify a worker before dispatch
// records it or handoff moves the old records and closes the old block.
func (r rexMux) newWindow(key, name, dir string, cmd ...string) (string, error) {
	id, err := r.openWindow(key, name, dir, cmd...)
	if err != nil || len(cmd) > 1 { // background attach uses separate argv
		return id, err
	}
	cli, _, _ := strings.Cut(strings.TrimPrefix(cmd[0], "command "), " ") // see workerCommand
	if _, ok := waitAgent(r, id, classifyCmd(cli)); !ok {
		if err := r.close(id); err != nil {
			return "", fmt.Errorf("%s did not start in %s and closing it failed: %w", cli, id, err)
		}
		return "", fmt.Errorf("%s did not start in Rex window %q", cli, name)
	}
	return id, nil
}

func (r rexMux) openWindow(key, name, dir string, cmd ...string) (string, error) {
	var w struct {
		Blocks []string `json:"block_ids"`
	}
	if err := rexJSON(&w, append([]string{"window", "new", name, "-s", key, "-c", dir, "--focus=false", "--json", "--"}, execArgv(cmd)...)...); err != nil {
		return "", err
	}
	if len(w.Blocks) == 0 {
		return "", fmt.Errorf("rex window new: no block in %q", name)
	}
	sessionsMu.Lock()
	sessionOf[w.Blocks[0]] = key
	sessionsMu.Unlock()
	return w.Blocks[0], nil
}

// newSession creates session label with one window running cmd, as newWindow
// runs it, and returns the session's key and the window's block.
func (r rexMux) newSession(label, window, dir string, cmd ...string) (key, block string, err error) {
	var s struct {
		ID      string `json:"session_id"`
		Windows []struct {
			Blocks []string `json:"block_ids"`
		} `json:"initial_windows"`
	}
	if err := rexJSON(&s, append([]string{"session", "new", label, "--window", window, "-c", dir, "--json", "--"}, execArgv(cmd)...)...); err != nil {
		return "", "", err
	}
	if s.ID == "" || len(s.Windows) == 0 || len(s.Windows[0].Blocks) == 0 {
		return s.ID, "", fmt.Errorf("rex session new: no block in %q", label)
	}
	sessionsMu.Lock()
	sessionOf[s.Windows[0].Blocks[0]] = s.ID
	sessionsMu.Unlock()
	return s.ID, s.Windows[0].Blocks[0], nil
}

// Read interactive startup files for the agent. Keep the block and its
// records after exit. Resume a stopped job before replacing its parent
// shell, since exec would discard the job table.
func execArgv(cmd []string) []string {
	line := cmd[0]
	if len(cmd) > 1 {
		q := make([]string, len(cmd))
		for i, c := range cmd {
			q[i] = shellQuote(c)
		}
		line = strings.Join(q, " ")
	}
	shell := cmp.Or(os.Getenv("SHELL"), "/bin/zsh")
	// Without a handler zsh abandons the line when the child dies from
	// SIGINT. A caught signal resets on exec, so Ctrl+C still reaches the CLI.
	return []string{shell, "-ic", "trap : INT; " + line + `; while [ -n "$(jobs -s)" ]; do fg; done; exec ` + shellQuote(shell) + " -i"}
}

// restart: Rex can't respawn a block, so cmd starts in a new window of the
// same name, the old block's records move to the new one, and the old block
// closes.
func (r rexMux) restart(id, dir, cmd string) (string, *agent.Report, error) {
	key, _, window, err := r.locate(id)
	if err != nil {
		return "", nil, err
	}
	nu, err := r.newWindow(key, window, dir, cmd)
	if err != nil {
		return "", nil, err
	}
	early := agent.ReadReport(agent.ReportsDir(r.dataDir), nu)
	if err := agent.MovePane(r.dataDir, r.dataDir, r.stateDir, id, nu); err != nil {
		_ = agent.MovePane(r.dataDir, r.dataDir, r.stateDir, nu, id) // put back what moved
		if cerr := r.close(nu); cerr != nil {
			return "", nil, fmt.Errorf("moving records to %s: %w; and closing it: %v", nu, err, cerr)
		}
		return "", nil, fmt.Errorf("moving records to %s (closed again): %w", nu, err)
	}
	if err := r.close(id); err != nil {
		return nu, early, fmt.Errorf("restarted in %s, but the old block %s did not close: %w", nu, id, err)
	}
	return nu, early, nil
}

// typeText types only into a block whose foreground program is an agent CLI:
// a shell would run the text as a command, also with an agent suspended under it.
func (r rexMux) typeText(id, text string) (string, error) {
	pid, err := r.panePID(id)
	if err != nil {
		return "", err
	}
	if pid == "" || classifyCmd(snapshotProcs().cmd[pid]) == "" {
		return "", errNotAgent
	}
	_, err = blockOut(text, id, "send")
	return pid, err
}

func (r rexMux) enter(id, pid string) error {
	// The CLI may have quit during the paste delay.
	current, err := r.panePID(id)
	if err != nil {
		return err
	}
	if current == "" || current != pid {
		return errNotAgent
	}
	_, err = blockOut("", id, "send-key", "enter")
	return err
}

// here is the dashboard's own session; ok is false when it isn't known.
func (r rexMux) here() (string, bool) {
	if r.from == "" {
		return "", false
	}
	key, err := blockSession(r.from)
	return key, err == nil
}

// selectSession shows session key in the app that opened the dashboard, on tab
// window when given: else the app picks the tab. It needs Remote Control, which
// is off by default.
func (r rexMux) selectSession(key, window string) error {
	if r.client == "" {
		return errors.New("no Rex app to show it in: open the dashboard with ctrl+a a")
	}
	args := []string{"-C", r.client, "do", "session.select", "session_id=" + key}
	if window != "" {
		args = append(args, "window_id="+window)
	}
	if _, err := rexOut("", args...); err != nil {
		return fmt.Errorf("turn on Remote Control in Rex > Settings > General to show another session (%w)", err)
	}
	return nil
}

func (r rexMux) focus(key, id string) error {
	here, ok := r.here()
	same := ok && key == here
	if !same || r.client != "" {
		window, err := windowOf(key, id) // as it is now, not at the last refresh
		if err != nil {
			return err
		}
		if err := r.selectSession(key, window); err != nil && !same {
			return err
		}
	}
	_, err := rexOut("", "focus", "-s", key, id)
	return err
}

func (r rexMux) showSession(key string) error {
	if here, ok := r.here(); ok && key == here {
		return nil
	}
	return r.selectSession(key, "")
}

// windowOf is the id of the window that holds block id in session key.
func windowOf(key, id string) (string, error) {
	s, err := inspectSession(key)
	if err != nil {
		return "", err
	}
	for _, p := range s.panes() {
		if p.id == id {
			return p.windowID, nil
		}
	}
	return "", fmt.Errorf("no Rex block %s", id)
}

func (r rexMux) close(id string) error {
	key, err := blockSession(id)
	if err != nil {
		return err
	}
	_, err = rexOut("", "block", "close", "-s", key, id)
	return err
}

// visible is always false: Rex says which sessions an app is attached to, not
// which block is on screen. DONE clears on a jump or a new prompt instead.
func (r rexMux) visible(string) bool { return false }
func (r rexMux) busy(string) bool    { return false }

func (r rexMux) panePID(id string) (string, error) {
	_, fg, err := process(id)
	return fg.pid(), err
}

func (r rexMux) optFile(opt string) string {
	return filepath.Join(r.dataDir, map[string]string{"last-seen": "seen", "codex-session": "codex-sessions"}[opt])
}

func (r rexMux) setOpt(id, opt, val string) error { return agent.SetKV(r.optFile(opt), id, val) }

func (r rexMux) opts(opt string) ([][2]string, error) {
	var kv [][2]string
	for k, v := range agent.ReadKV(r.optFile(opt)) {
		kv = append(kv, [2]string{k, v})
	}
	return kv, nil
}

func (r rexMux) current() string { return cmp.Or(r.from, os.Getenv("REX_BLOCK")) }

func (r rexMux) alive() bool {
	_, err := rexOut("", "ls")
	return err == nil
}
