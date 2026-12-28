package tmux

import (
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"

	"github.com/Fenho/agent-monitor-go/internal/agent"
)

// Mux is what agent-monitor needs from a terminal multiplexer. tmux and Rex
// implement it; discovery, state, reports and the workflow are shared.
// A session key names a session to the multiplexer (tmux: its name; Rex: its
// id, since Rex labels can repeat).
type Mux interface {
	Name() string // "tmux" or "rex"
	listPanes() ([]pane, error)
	capture(id string) string
	captureStyled(id string) string // the end of the screen with its escape sequences
	// front is the program in the pane's foreground: its pid and command line.
	front(id string) (pid, cmd string, err error)
	sessionOf(id string) (key, name string, err error)
	locate(id string) (key, name, window string, err error)
	sessionPanes(key string) ([]string, error)
	windowNames(key string) ([]string, error)
	findWindow(key, name string) (id, dir string, err error)
	// newWindow opens window name in the session without focusing it, running
	// cmd: one shell command line, or several words passed as they are.
	newWindow(key, name, dir string, cmd ...string) (string, error)
	// restart runs cmd in pane id instead of what runs there, and returns the
	// pane it now runs in and any report filed in the new block during startup.
	restart(id, dir, cmd string) (string, *agent.Report, error)
	typeText(id, text string) (string, error)
	enter(id, pid string) error
	focus(key, id string) error
	showSession(key string) error
	close(id string) error
	visible(id string) bool
	busy(id string) bool // keys sent now would not reach the program (tmux copy mode)
	panePID(id string) (string, error)
	setOpt(id, opt, val string) error
	opts(opt string) ([][2]string, error) // pane id, value; in pane order
	current() string                      // the pane this command runs from, or ""
	alive() bool
}

// paneScanner is an optional Mux capability for backends that fetch panes and
// their screen tails in one round trip for Scan.
type paneScanner interface {
	scanPanes() ([]pane, error)
}

// mux is the backend this process works with: tmux unless main picks Rex.
var mux Mux = tmuxMux{}

// NewTmux is the tmux backend.
func NewTmux() Mux { return tmuxMux{} }

// Use makes m the backend for this process.
func Use(m Mux) { mux = m }

// Backend is the name of the backend in use.
func Backend() string { return mux.Name() }

// Focus shows pane id, in session key, to the user.
func Focus(key, id string) error { return mux.focus(key, id) }

// ShowSession shows session key to the user.
func ShowSession(key string) error { return mux.showSession(key) }

// Close closes a pane and whatever runs in it.
func Close(id string) error { return mux.close(id) }

type tmuxMux struct{}

func (tmuxMux) Name() string               { return "tmux" }
func (tmuxMux) listPanes() ([]pane, error) { return listPanes() }

func (tmuxMux) capture(id string) string {
	out, _ := exec.Command("tmux", "capture-pane", "-p", "-t", id, "-S", "-20").Output()
	return string(out)
}

func (tmuxMux) captureStyled(id string) string {
	out, _ := exec.Command("tmux", "capture-pane", "-e", "-p", "-t", id).Output()
	return string(out)
}

// front prefers an agent CLI over the wrapper that started it. Only processes
// in the terminal's foreground group count: an agent suspended under a shell
// is not in front.
func (tmuxMux) front(id string) (string, string, error) {
	tty, err := tmuxOut("display-message", "-p", "-t", id, "#{pane_tty}")
	if err != nil {
		return "", "", err
	}
	out, err := exec.Command("ps", "-o", "pid=,pgid=,tpgid=,command=", "-t", strings.TrimPrefix(tty, "/dev/")).Output()
	if err != nil && len(out) > 0 {
		return "", "", err
	}
	var pid, cmd string // ps exits 1 and prints nothing when the pane runs nothing
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		if len(f) < 4 || f[1] != f[2] {
			continue
		}
		c := strings.Join(f[3:], " ")
		if classifyCmd(c) != "" {
			return f[0], c, nil
		}
		if pid == "" || f[0] == f[1] {
			pid, cmd = f[0], c
		}
	}
	return pid, cmd, nil
}

func (tmuxMux) sessionOf(id string) (string, string, error) {
	s, err := tmuxOut("display-message", "-p", "-t", id, "#{session_name}")
	return s, s, err
}

func (tmuxMux) locate(id string) (string, string, string, error) {
	out, err := tmuxOut("display-message", "-p", "-t", id, "#{session_name}\t#{window_name}")
	session, window, _ := strings.Cut(out, "\t")
	return session, session, window, err
}

// sessionPanes lists the pane ids of a session ("=" forces an exact name).
func (tmuxMux) sessionPanes(key string) ([]string, error) {
	out, err := tmuxOut("list-panes", "-s", "-t", "="+key, "-F", "#{pane_id}")
	return strings.Fields(out), err
}

func (tmuxMux) windowNames(key string) ([]string, error) {
	out, err := tmuxOut("list-windows", "-t", "="+key, "-F", "#{window_name}")
	return strings.Split(out, "\n"), err
}

func (tmuxMux) findWindow(key, name string) (string, string, error) {
	// list-panes, not display-message: that one falls back to the current pane
	// when the window doesn't exist.
	out, err := tmuxOut("list-panes", "-t", "="+key+":="+name, "-F", "#{pane_id}\t#{pane_current_path}")
	id, dir, _ := strings.Cut(strings.Split(out, "\n")[0], "\t")
	return id, dir, err
}

func (tmuxMux) newWindow(key, name, dir string, cmd ...string) (string, error) {
	return tmuxOut(append([]string{"new-window", "-d", "-P", "-F", "#{pane_id}", "-t", "=" + key + ":", "-n", name, "-c", dir}, cmd...)...)
}

func (tmuxMux) restart(id, dir, cmd string) (string, *agent.Report, error) {
	_, err := tmuxOut("respawn-pane", "-k", "-t", id, "-c", dir, cmd)
	return id, nil, err
}

func (tmuxMux) typeText(id, text string) (string, error) {
	_, err := tmuxOut("send-keys", "-t", id, "-l", text)
	return "", err
}

func (tmuxMux) enter(id, pid string) error {
	_, err := tmuxOut("send-keys", "-t", id, "Enter")
	return err
}

func (tmuxMux) focus(_, id string) error     { return Jump(id) }
func (tmuxMux) showSession(key string) error { return Jump("=" + key + ":^.{top-left}") }
func (tmuxMux) close(id string) error        { return KillPane(id) }

// visible: in an active window of an attached tmux session.
func (tmuxMux) visible(id string) bool {
	if id == "" {
		return false
	}
	out, err := exec.Command("tmux", "display-message", "-p", "-t", id, "#{session_attached}\t#{window_active}").Output()
	if err != nil {
		return false
	}
	f := strings.Split(strings.TrimSpace(string(out)), "\t")
	return len(f) == 2 && f[0] != "" && f[0] != "0" && f[1] == "1"
}

func (tmuxMux) busy(id string) bool {
	mode, err := tmuxOut("display-message", "-p", "-t", id, "#{pane_in_mode}")
	return err != nil || mode != "0"
}

func (tmuxMux) panePID(id string) (string, error) {
	return tmuxOut("display-message", "-p", "-t", id, "#{pane_pid}")
}

func (tmuxMux) setOpt(id, opt, val string) error {
	_, err := tmuxOut("set-option", "-p", "-t", id, "@agent-monitor-"+opt, val)
	return err
}

func (tmuxMux) opts(opt string) ([][2]string, error) {
	out, err := tmuxOut("list-panes", "-a", "-F", "#{pane_id} #{@agent-monitor-"+opt+"}")
	var kv [][2]string
	for _, line := range strings.Split(out, "\n") {
		id, v, _ := strings.Cut(line, " ")
		kv = append(kv, [2]string{id, v})
	}
	return kv, err
}

func (tmuxMux) current() string {
	if p := os.Getenv("TMUX_PANE"); p != "" {
		return p
	}
	p, _ := tmuxOut("display-message", "-p", "#{pane_id}")
	return p
}

func (tmuxMux) alive() bool {
	_, err := tmuxOut("list-sessions")
	return err == nil
}

func errNoPane(cmd string) error {
	return fmt.Errorf("not in a tmux pane or Rex block ($TMUX_PANE and $REX_BLOCK are unset): run %s from one", cmd)
}

// Detect picks the backend from the environment: tmux when only $TMUX or
// $TMUX_PANE is set (popups and run-shell jobs get only $TMUX), Rex when only
// $REX_BLOCK is. With both (tmux run inside Rex, or the reverse) the nearer
// ancestor of this process wins; with neither, or neither an ancestor, tmux.
func Detect() string {
	tm := os.Getenv("TMUX") != "" || os.Getenv("TMUX_PANE") != ""
	switch rx := os.Getenv("REX_BLOCK") != ""; {
	case !rx:
		return "tmux"
	case !tm:
		return "rex"
	}
	var tmuxPID, rexPID string
	if f := strings.Split(os.Getenv("TMUX"), ","); len(f) > 1 {
		tmuxPID = f[1] // socket,server pid,session
	} else {
		tmuxPID, _ = tmuxMux{}.panePID(os.Getenv("TMUX_PANE"))
	}
	if child, _, err := process(os.Getenv("REX_BLOCK")); err == nil {
		rexPID = child.pid()
	}
	return nearer(snapshotProcs().ancestors(strconv.Itoa(os.Getpid())), tmuxPID, rexPID)
}

// nearer is "rex" when rexPID comes before tmuxPID in chain (this process,
// then its parent, ...), else "tmux".
func nearer(chain []string, tmuxPID, rexPID string) string {
	for _, p := range chain {
		switch p {
		case "":
		case tmuxPID:
			return "tmux"
		case rexPID:
			return "rex"
		}
	}
	return "tmux"
}

// codexSearch is where CallerPane looks for a Codex thread's pane, in order.
var codexSearch = []Mux{tmuxMux{}}

// SearchCodex sets where CallerPane and ThreadPane look for Codex threads.
func SearchCodex(ms ...Mux) { codexSearch = ms }

// ThreadPane finds the pane of Codex thread id, by its title (see CallerPane),
// and selects its backend. Both backends can retain a stale title.
func ThreadPane(id string) string { return findCodexPane(id, "") }

// CodexHookPane permits a hook to use a verified environment pane while
// the title is not set. CallerPane never uses this fallback for commands.
func CodexHookPane(thread, fallback string) string {
	return findCodexPane(thread, fallback)
}

const threadFormat = "#{pane_id}\t#{pane_dead}\t#{@agent-monitor-codex-session}\t#{pane_title}"

func findCodexPane(thread, fallback string) string {
	if thread == "" {
		return ""
	}
	var local string
	for _, m := range codexSearch {
		var panes []pane
		if m.Name() == "tmux" {
			out, err := tmuxOut("list-panes", "-a", "-F", threadFormat)
			if err != nil {
				continue
			}
			for _, line := range strings.Split(out, "\n") {
				f := strings.SplitN(line, "\t", 4)
				// tmuxOut trims trailing tabs from a final empty title and binding.
				if len(f) >= 2 && f[1] == "0" {
					for len(f) < 4 {
						f = append(f, "")
					}
					panes = append(panes, pane{id: f[0], codexSession: f[2], title: f[3]})
				}
			}
		} else {
			var err error
			panes, err = m.listPanes()
			if err != nil {
				continue
			}
		}
		for _, p := range panes {
			match := paneForThread(p.id+"\t"+p.title, thread) == p.id
			if !match && (fallback == "" || p.id != fallback || m.Name() != Backend()) {
				continue
			}
			pid, cmd, err := m.front(p.id)
			if err != nil || classifyCmd(cmd) != agent.KindCodex {
				continue
			}
			// /new and /resume change threads without changing the PID.
			// The live title must win so SessionStart can replace the old binding.
			if match {
				Use(m)
				return p.id
			}
			// A daemon can inherit another live Codex's pane. Require positive
			// evidence for the fallback and never override another thread's title.
			bound, id, ok := strings.Cut(p.codexSession, " ")
			if ok && bound == pid && id == thread && !codexTitleID.MatchString(codexThreadPrefix(p.title)) {
				local = p.id
			}
		}
	}
	return local
}

// startWatch starts `agent-monitor watch` for Rex, detached; its lock keeps
// one running. tmux starts it from ~/.tmux.conf instead.
var startWatch = func() {
	if mux.Name() == "rex" {
		startRexWatch()
	}
}

// startRexWatch starts the Rex watch whatever backend is in use (see Move).
var startRexWatch = func() { startDetached("rex", "watch") }

// startDeliver starts `agent-monitor deliver` for backend, detached. Its lock
// keeps one running per data dir.
var startDeliver = func(backend string) { startDetached(backend, "deliver") }

func startDetached(backend, cmdName string) {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	cmd := exec.Command(exe, "--backend", backend, cmdName) // stdio: /dev/null
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if cmd.Start() == nil {
		go func() { _ = cmd.Wait() }() // Release would leave a dead process for as long as this one runs
	}
}
