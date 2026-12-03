// Package tmux is the integration surface with tmux: enumerate panes, decide
// which ones are Claude Code agents (by walking the pane's process tree),
// resolve git branches, and jump the client to a pane.
package tmux

import (
	"fmt"
	"os"
	"os/exec"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/Fenho/agent-monitor-go/internal/agent"
	"github.com/Fenho/agent-monitor-go/internal/state"
)

// pane is one row of `tmux list-panes -a`.
type pane struct {
	id          string
	pid         string
	session     string
	windowIndex string
	windowName  string
	paneIndex   string
	title       string
	command     string
	path        string
}

const paneFormat = "#{pane_id}\t#{pane_pid}\t#{session_name}\t#{window_index}\t#{window_name}\t#{pane_current_command}\t#{pane_current_path}\t#{pane_index}\t#{pane_title}"

// processes the dashboard's own helper binaries should never be mistaken for an
// agent even though their names contain "claude".
var notAnAgent = []string{"claude-dashboard", "agent-monitor", "claude-state-hook", "claude-notify", "claude-pr-tracker"}

func listPanes() ([]pane, error) {
	out, err := exec.Command("tmux", "list-panes", "-a", "-F", paneFormat).Output()
	if err != nil {
		return nil, err
	}
	var panes []pane
	for _, line := range strings.Split(strings.TrimRight(string(out), "\n"), "\n") {
		if line == "" {
			continue
		}
		f := strings.Split(line, "\t")
		if len(f) < 9 {
			continue
		}
		panes = append(panes, pane{
			id: f[0], pid: f[1], session: f[2],
			windowIndex: f[3], windowName: f[4], command: f[5], path: f[6], paneIndex: f[7], title: f[8],
		})
	}
	return panes, nil
}

// procTree is a snapshot of the process table used to test whether a pane runs
// Claude anywhere in its descendant tree.
type procTree struct {
	cmd      map[string]string   // pid -> full command line
	children map[string][]string // ppid -> child pids
}

func snapshotProcs() procTree {
	t := procTree{cmd: map[string]string{}, children: map[string][]string{}}
	out, err := exec.Command("ps", "-axo", "pid=,ppid=,command=").Output()
	if err != nil {
		return t
	}
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		pid, ppid := fields[0], fields[1]
		// command is everything after pid and ppid; recover spaces.
		cmd := strings.TrimSpace(line)
		cmd = strings.TrimSpace(strings.TrimPrefix(cmd, pid))
		cmd = strings.TrimSpace(strings.TrimPrefix(cmd, ppid))
		t.cmd[pid] = cmd
		t.children[ppid] = append(t.children[ppid], pid)
	}
	return t
}

// claudePID returns pid or its first descendant that is a Claude agent
// process, or "" if there is none.
func (t procTree) claudePID(pid string) string {
	seen := map[string]bool{}
	stack := []string{pid}
	for len(stack) > 0 {
		p := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if seen[p] {
			continue
		}
		seen[p] = true
		if isClaudeCmd(t.cmd[p]) {
			return p
		}
		stack = append(stack, t.children[p]...)
	}
	return ""
}

func isClaudeCmd(cmd string) bool {
	lc := strings.ToLower(cmd)
	if !strings.Contains(lc, "claude") {
		return false
	}
	for _, ex := range notAnAgent {
		if strings.Contains(lc, ex) {
			return false
		}
	}
	return true
}

func branchOf(path string, cache map[string]string) string {
	if b, ok := cache[path]; ok {
		return b
	}
	out, err := exec.Command("git", "-C", path, "rev-parse", "--abbrev-ref", "HEAD").Output()
	b := ""
	if err == nil {
		b = strings.TrimSpace(string(out))
		if b == "HEAD" { // detached
			b = ""
		}
	}
	cache[path] = b
	return b
}

// Scan enumerates Claude agents, reads their state, and groups them into projects
// (one per tmux session). stateDir is where the hook writes per-pane state.
// free lists the sessions with no agent running, sorted.
func Scan(stateDir string) (projects []agent.Project, free []string, err error) {
	panes, err := listPanes()
	if err != nil {
		return nil, nil, err
	}
	perWindow := map[string]int{} // agents per session:window, to disambiguate labels
	procs := snapshotProcs()
	branchCache := map[string]string{}

	bySession := map[string]*agent.Project{}
	var order []string

	for _, p := range panes {
		cpid := procs.claudePID(p.pid)
		if cpid == "" {
			if _, ok := bySession[p.session]; !ok && !slices.Contains(free, p.session) {
				free = append(free, p.session)
			}
			continue
		}
		perWindow[p.session+":"+p.windowIndex]++
		st, ts := state.Read(stateDir, strings.TrimPrefix(p.id, "%"))
		tail, _ := exec.Command("tmux", "capture-pane", "-p", "-t", p.id, "-S", "-15").Output()
		if st == state.Unknown || st == state.Idle || (st == state.Thinking && time.Since(ts) > time.Minute) {
			st = state.FromPane(string(tail))
		}
		a := agent.Agent{
			PaneID:      p.id,
			Session:     p.session,
			WindowIndex: p.windowIndex,
			WindowName:  p.windowName,
			PaneIndex:   p.paneIndex,
			Label:       p.windowName + "." + p.paneIndex,
			Path:        p.path,
			Branch:      branchOf(p.path, branchCache),
			PID:         p.pid,
			State:       st,
			PlanMode:    strings.Contains(string(tail), "plan mode on"), // Claude Code's footer
			// Claude titles the pane "<status glyph> <topic>"; keep the topic.
			Title:     strings.TrimLeftFunc(p.title, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }),
			ClaudePID: cpid,
		}
		q, ok := bySession[p.session]
		if !ok {
			q = &agent.Project{Session: p.session}
			bySession[p.session] = q
			order = append(order, p.session)
		}
		q.Agents = append(q.Agents, a)
	}

	sort.Strings(order)
	projects = make([]agent.Project, 0, len(order))
	for _, s := range order {
		q := *bySession[s]
		for i, a := range q.Agents {
			if perWindow[a.Session+":"+a.WindowIndex] == 1 {
				q.Agents[i].Label = a.WindowName // alone in its window: no pane suffix
			}
		}
		projects = append(projects, q)
	}
	// A session whose first panes weren't agents may have been marked free early.
	free = slices.DeleteFunc(free, func(s string) bool { _, ok := bySession[s]; return ok })
	sort.Strings(free)
	return projects, free, nil
}

// ProcessStart is when process pid started.
func ProcessStart(pid string) (time.Time, error) {
	cmd := exec.Command("ps", "-o", "lstart=", "-p", pid)
	cmd.Env = append(os.Environ(), "LC_ALL=C") // fixed English date format
	out, err := cmd.Output()
	if err != nil {
		return time.Time{}, fmt.Errorf("ps %s: %w", pid, err)
	}
	return time.ParseInLocation("Mon Jan _2 15:04:05 2006", strings.TrimSpace(string(out)), time.Local)
}

// KillPane closes a pane and whatever runs in it.
func KillPane(paneID string) error {
	return exec.Command("tmux", "kill-pane", "-t", paneID).Run()
}

// Jump moves the client to the given pane and selects it, so closing the popup
// lands the user on that agent.
func Jump(paneID string) error {
	// switch-client crosses sessions; select-window alone stays in the current one.
	if err := exec.Command("tmux", "switch-client", "-t", paneID).Run(); err != nil {
		return err
	}
	if err := exec.Command("tmux", "select-window", "-t", paneID).Run(); err != nil {
		return err
	}
	return exec.Command("tmux", "select-pane", "-t", paneID).Run()
}
