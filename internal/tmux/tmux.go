// Package tmux is the integration surface with tmux: enumerate panes, decide
// which ones are AI coding agents (Claude Code, Antigravity, Gemini CLI, Codex) by
// walking each pane's process tree, resolve git branches, and jump to a pane.
package tmux

import (
	"cmp"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/Fenho/agent-monitor-go/internal/agent"
	"github.com/Fenho/agent-monitor-go/internal/state"
)

// pane is one row of `tmux list-panes -a`.
type pane struct {
	owner        identity
	id           string
	pid          string
	session      string // name, as shown
	sessionKey   string // see Mux; tmux: the name
	windowIndex  string
	windowName   string
	windowID     string // Rex only
	paneIndex    string
	title        string
	command      string
	path         string
	codexSession string
	screen       string // pre-fetched tail from paneScanner (when hasScreen is true)
	hasScreen    bool
	visible      bool // session is attached and window is active
	dead         bool // its program exited (remain-on-exit): pid is stale
}

const paneFormat = "#{pane_id}\t#{pane_pid}\t#{session_name}\t#{window_index}\t#{window_name}\t#{pane_current_command}\t#{pane_current_path}\t#{pane_index}\t#{pane_title}\t#{session_attached}\t#{window_active}\t#{@agent-monitor-codex-session}\t#{pane_dead}"

// processes the dashboard's own helper binaries should never be mistaken for an
// agent even though their names contain "claude".
var notAnAgent = []string{"claude-dashboard", "agent-monitor", "claude-state-hook", "claude-notify", "claude-pr-tracker"}

// non-interactive management subcommands that should not be treated as live agents.
var agyNonAgentSubcmds = map[string]bool{
	"acp": true, "agent": true, "agents": true, "changelog": true,
	"conversations": true, "help": true, "install": true, "mcp": true,
	"mic-serve": true, "models": true, "plugin": true, "plugins": true,
	"remote-control": true, "update": true, "usage": true,
}

var geminiNonAgentSubcmds = map[string]bool{
	"mcp": true, "extensions": true, "hooks": true, "help": true,
}

var codexNonAgentSubcmds = map[string]bool{
	"agents": true, "app": true, "app-server": true, "archive": true, "cloud": true,
	"completion": true, "debug": true, "delete": true, "doctor": true, "e": true,
	"exec": true, "exec-server": true, "features": true, "help": true, "login": true,
	"logout": true, "mcp": true, "mcp-server": true, "migrate-nfs-db": true,
	"migrate-rollouts": true, "plugin": true, "queue": true, "remote-control": true,
	"review": true, "sandbox": true, "unarchive": true, "update": true,
}

var claudeNonAgentSubcmds = map[string]bool{
	"agents": true, "daemon": true, "bg-pty-host": true, "bg-spare": true, "mcp": true, "update": true,
}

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
		if len(f) < 11 {
			continue
		}
		panes = append(panes, pane{
			id: f[0], pid: f[1], session: f[2], sessionKey: f[2],
			windowIndex: f[3], windowName: f[4], command: f[5], path: f[6], paneIndex: f[7], title: f[8],
			visible: f[9] != "" && f[9] != "0" && f[10] == "1",
		})
		if len(f) > 11 {
			panes[len(panes)-1].codexSession = f[11]
		}
		if len(f) > 12 {
			panes[len(panes)-1].dead = f[12] == "1"
		}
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

// ancestors is pid, its parent, and so on up.
func (t procTree) ancestors(pid string) []string {
	parent := map[string]string{}
	for pp, kids := range t.children {
		for _, k := range kids {
			parent[k] = pp
		}
	}
	var chain []string
	for seen := map[string]bool{}; pid != "" && !seen[pid]; pid = parent[pid] {
		seen[pid] = true
		chain = append(chain, pid)
	}
	return chain
}

// Rex already reports the foreground process. Searching its descendants
// could pick up an agent suspended under a shell. tmux gives us the root.
func (t procTree) paneAgent(m Mux, pid string) (string, agent.Kind) {
	if m.Name() == "rex" {
		if kind := classifyCmd(t.cmd[pid]); kind != "" {
			return pid, kind
		}
		return "", ""
	}
	return t.agentPID(pid)
}

// agentPID returns pid or its shallowest descendant that is a supported agent
// process, along with its kind, or ("", "") if there is none.
func (t procTree) agentPID(pid string) (string, agent.Kind) {
	seen := map[string]bool{}
	queue := []string{pid}
	for len(queue) > 0 {
		p := queue[0]
		queue = queue[1:]
		if seen[p] {
			continue
		}
		seen[p] = true
		if kind := classifyCmd(t.cmd[p]); kind != "" {
			return p, kind
		}
		queue = append(queue, t.children[p]...)
	}
	return "", ""
}

// classifyCmd identifies whether a process command line is a supported agent CLI.
func classifyCmd(cmd string) agent.Kind {
	fields := strings.Fields(cmd)
	if len(fields) == 0 {
		return ""
	}
	rawExe := strings.ToLower(fields[0])
	exe := strings.ToLower(filepath.Base(fields[0]))
	args := fields[1:]

	// Only the program (and a JS runtime's script) can make it a non-agent: a
	// dispatched worker's prompt is on its command line and names agent-monitor.
	prog := rawExe
	if isJSRuntime(exe) {
		if script, _ := firstNonFlagArg(args); script != "" {
			prog += " " + strings.ToLower(script)
		}
	}
	for _, ex := range notAnAgent {
		if strings.Contains(prog, ex) {
			return ""
		}
	}

	// Antigravity CLI (`agy` / `antigravity`).
	if exe == "agy" || exe == "antigravity" {
		if isNonAgentArgs(args, agyNonAgentSubcmds) {
			return ""
		}
		return agent.KindAntigravity
	}

	if exe == "codex" || exe == "codex-aarch64-apple-darwin" || exe == "codex-x86_64-apple-darwin" ||
		exe == "codex-aarch64-unknown-linux-musl" || exe == "codex-x86_64-unknown-linux-musl" {
		return classifyCodex(args)
	}

	// Gemini CLI (`gemini` or `node .../gemini-cli/...`).
	if exe == "gemini" {
		if isNonAgentArgs(args, geminiNonAgentSubcmds) {
			return ""
		}
		return agent.KindGemini
	}
	if isJSRuntime(exe) {
		if script, rest := firstNonFlagArg(args); script != "" {
			s := strings.ToLower(script)
			sb := filepath.Base(s)
			if sb == "codex" || (sb == "codex.js" && strings.Contains(s, "/@openai/codex/")) {
				return classifyCodex(rest)
			}
			if sb == "gemini" || sb == "gemini.js" || strings.Contains(s, "@google/gemini-cli") || strings.Contains(s, "/gemini-cli/") {
				if isNonAgentArgs(rest, geminiNonAgentSubcmds) {
					return ""
				}
				return agent.KindGemini
			}
			if strings.Contains(s, ".claude") || sb == "claude" || strings.Contains(s, "/claude-code/") {
				if isNonAgentArgs(rest, claudeNonAgentSubcmds) {
					return ""
				}
				return agent.KindClaude
			}
		}
	}

	// Claude Code (`claude` or versioned binary under `.../claude/versions/...`).
	if exe == "claude" || strings.Contains(rawExe, "/claude/") || strings.Contains(rawExe, "claude.app/") {
		if isNonAgentArgs(args, claudeNonAgentSubcmds) {
			return ""
		}
		return agent.KindClaude
	}

	return ""
}

// Codex options with values may precede a subcommand. A bare -- ends option
// parsing and makes the next token an interactive prompt.
func classifyCodex(args []string) agent.Kind {
	for i := 0; i < len(args); i++ {
		switch a := args[i]; a {
		case "--":
			return agent.KindCodex
		case "-h", "--help", "-V", "--version":
			return ""
		case "-c", "--config", "--enable", "--disable", "--remote", "--remote-auth-token-env",
			"--env", "-i", "--image", "-m", "--model", "--local-provider", "-p", "--profile",
			"-s", "--sandbox", "-C", "--cd", "--add-dir", "-a", "--ask-for-approval":
			i++
		default:
			if !strings.HasPrefix(a, "-") {
				if codexNonAgentSubcmds[a] {
					return ""
				}
				return agent.KindCodex
			}
		}
	}
	return agent.KindCodex
}

func isJSRuntime(exe string) bool {
	return exe == "node" || exe == "bun" || exe == "deno"
}

func firstNonFlagArg(args []string) (string, []string) {
	for i, a := range args {
		if !strings.HasPrefix(a, "-") {
			return a, args[i+1:]
		}
	}
	return "", nil
}

func isNonAgentArgs(args []string, subcmds map[string]bool) bool {
	for _, a := range args {
		if a == "--help" || a == "-h" || a == "--version" || a == "-v" {
			return true
		}
		if strings.HasPrefix(a, "-") {
			continue
		}
		return subcmds[strings.ToLower(a)]
	}
	return false
}

func isClaudeCmd(cmd string) bool {
	return classifyCmd(cmd) == agent.KindClaude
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

// Scan enumerates supported AI agents (Claude Code, Antigravity, Gemini CLI, Codex),
// reads their state, and groups them into projects (one per session).
// stateDir is where hooks write per-pane state; dataDir (may be empty) is where
// workers' reports live. free lists the sessions with no agent running, sorted.
// live is the panes whose records to keep: under tmux the agents' panes (its
// pane ids are reused), under Rex every block (a restarted CLI leaves a shell).
func Scan(stateDir, dataDir string) (projects, free []agent.Project, live []string, err error) {
	return scan(mux, stateDir, dataDir, false, nil)
}

// ScanBoard also keeps Rex sessions without terminal blocks for progress,
// and returns every pane id listed by the multiplexer (with or without an agent).
// Those sessions have no pane to put in the board's FREE row.
func ScanBoard(stateDir, dataDir string) (projects, free, withoutTerminal []agent.Project, live, allPanes []string, err error) {
	m := mux
	if r, ok := m.(rexMux); ok {
		r.withoutTerminal = &withoutTerminal
		m = r
	}
	projects, free, live, allPanes, err = scanWith(m, stateDir, dataDir, false, nil)
	return
}

// scan is Scan on backend m; readOnly leaves the state dir alone (Scan
// clears Done for visible panes otherwise).
func scan(m Mux, stateDir, dataDir string, readOnly bool, reports resumeCache) (projects, free []agent.Project, live []string, err error) {
	projects, free, live, _, err = scanWith(m, stateDir, dataDir, readOnly, reports)
	return
}

func scanWith(m Mux, stateDir, dataDir string, readOnly bool, reports resumeCache) (projects, free []agent.Project, live, allPanes []string, err error) {
	var (
		panes      []pane
		procs      procTree
		wg0        sync.WaitGroup
		claudeJobs []claudeBackground
	)
	wg0.Add(3)
	go func() {
		defer wg0.Done()
		if ps, ok := m.(paneScanner); ok {
			panes, err = ps.scanPanes()
		} else {
			panes, err = m.listPanes()
		}
	}()
	go func() { defer wg0.Done(); procs = snapshotProcs() }()
	go func() { defer wg0.Done(); claudeJobs = claudeBackgroundSessions() }()
	wg0.Wait()
	if err != nil {
		return nil, nil, nil, nil, err
	}
	perWindow := map[string]int{} // agents per session:window, to disambiguate labels

	type foundPane struct {
		p    pane
		pid  string
		kind agent.Kind
	}
	var found []foundPane
	var agyPIDs []string
	claudeClients := map[string]string{}
	names := map[string]string{} // session key -> name

	for _, p := range panes {
		names[p.sessionKey] = p.session
		allPanes = append(allPanes, p.id)
		if m.Name() == "rex" {
			live = append(live, p.id)
		}
		if p.dead {
			continue // its pid may belong to another process by now
		}
		apid, kind := procs.paneAgent(m, p.pid)
		if apid == "" {
			continue
		}
		if m.Name() != "rex" {
			live = append(live, p.id)
		}
		found = append(found, foundPane{p: p, pid: apid, kind: kind})
		if kind == agent.KindAntigravity {
			agyPIDs = append(agyPIDs, apid)
		} else if kind == agent.KindClaude {
			claudeClients[p.id] = claudeAttachment(procs.cmd[apid])
		}
	}
	if reports != nil {
		agyPIDs = includeForegroundAgy(agyPIDs, panes)
	}
	attached, detached := placeClaudeBackgrounds(claudeJobs, panes, claudeClients)

	// Fetch pane tails, unique git branches, and Antigravity metadata concurrently.
	tails := make([]string, len(found))
	var uniquePaths []string
	pathSeen := map[string]bool{}
	for _, fp := range found {
		if fp.p.path != "" && !pathSeen[fp.p.path] {
			pathSeen[fp.p.path] = true
			uniquePaths = append(uniquePaths, fp.p.path)
		}
	}
	branchResults := make([]string, len(uniquePaths))

	var (
		agyIDs  map[string]string
		agyLogs map[string]string
		agyMeta map[string]agySummary
		wg      sync.WaitGroup
	)
	if len(agyPIDs) > 0 {
		wg.Add(2)
		go func() { defer wg.Done(); agyIDs, agyLogs = agyConversationIDs(agyPIDs) }()
		go func() { defer wg.Done(); agyMeta = agySummaries(antigravityDir()) }()
	}
	for i, fp := range found {
		if fp.p.hasScreen {
			tails[i] = fp.p.screen
			continue
		}
		wg.Add(1)
		go func(i int, id string) {
			defer wg.Done()
			tails[i] = m.capture(id)
		}(i, fp.p.id)
	}
	for i, path := range uniquePaths {
		wg.Add(1)
		go func(i int, path string) {
			defer wg.Done()
			branchResults[i] = branchOf(path, map[string]string{})
		}(i, path)
	}
	wg.Wait()

	branchCache := make(map[string]string, len(uniquePaths))
	for i, path := range uniquePaths {
		branchCache[path] = branchResults[i]
	}

	bySession := map[string]*agent.Project{}
	var order []string
	addAgent := func(a agent.Agent) {
		q, ok := bySession[a.SessionKey]
		if !ok {
			q = &agent.Project{Session: a.Session, SessionKey: a.SessionKey}
			bySession[a.SessionKey] = q
			order = append(order, a.SessionKey)
		}
		q.Agents = append(q.Agents, a)
	}

	indexIDs := sync.OnceValue(readCodexIDs)
	if reports != nil {
		for block := range reports {
			if !slices.Contains(live, block) {
				delete(reports, block)
			}
		}
		for _, p := range panes {
			if p.owner.pid == 0 {
				continue
			}
			var ids codexIDs
			if p.owner.name == "codex" {
				ids = indexIDs()
			}
			reports.update(p, p.owner, ids, agyIDs[strconv.Itoa(p.owner.pid)])
		}
	}
	for i, fp := range found {
		p := fp.p
		perWindow[p.sessionKey+":"+p.windowIndex]++

		var sessionID, conversationKey string
		var summary agySummary
		job, background := attached[p.id]
		if fp.kind == agent.KindAntigravity {
			sessionID = agyIDs[fp.pid]
			conversationKey = sessionID
			summary = agyMeta[sessionID]
		} else if fp.kind == agent.KindCodex {
			pid, id, _ := strings.Cut(p.codexSession, " ")
			if pid == fp.pid && id != "" {
				sessionID = id
			} else {
				sessionID = indexIDs().resolve(p.title)
			}
		} else if background {
			sessionID, conversationKey = job.SessionID, job.SessionID
		}

		paneKey := strings.TrimPrefix(p.id, "%")
		st, ts := state.ReadNewest(stateDir, paneKey, conversationKey)
		lastChange := ts
		tailStr := tails[i]
		paneSt := paneState(fp.kind, tailStr)
		st, ts = resolveState(st, ts, paneSt)
		if st == state.Done && p.visible && !readOnly { // seen
			_ = state.ClearDone(stateDir, paneKey, conversationKey)
			st, ts = state.Idle, time.Time{}
		}
		if fp.kind == agent.KindAntigravity && summary.status == "CASCADE_RUN_STATUS_WAITING_FOR_USER" {
			st = state.Waiting
		}

		// Only shown: lookups and records keep the window's stored name.
		name := shownName(fp.kind, p)

		a := agent.Agent{
			Kind:        fp.kind,
			PaneID:      p.id,
			SessionID:   sessionID,
			Session:     p.session,
			SessionKey:  p.sessionKey,
			WindowIndex: p.windowIndex,
			WindowName:  p.windowName,
			PaneIndex:   p.paneIndex,
			Label:       name + "." + p.paneIndex,
			Path:        p.path,
			Branch:      branchOf(p.path, branchCache),
			PID:         p.pid,
			State:       st,
			StateSince:  ts,
			LastChange:  lastChange,
			Title:       agentTitle(fp.kind, p.title, name, summary.title),
			AgentPID:    fp.pid,
			Effort:      effortOf(fp.kind, fp.pid, p.title, procs.cmd[fp.pid], sessionID, agyLogs[fp.pid]),
		}
		if background {
			job.apply(&a)
			if st == state.Done || paneSt == state.Waiting || paneSt == state.Thinking {
				a.State = st
			}
		}
		if dataDir != "" {
			a.Report = agent.ReadReport(agent.ReportsDir(dataDir), paneKey)
		}
		if a.Report != nil && st != state.Thinking {
			a.OutOfUsage = usageLimitOf(fp.kind, tailStr)
		}
		addAgent(a)
	}
	for _, a := range detached {
		if st, ts := state.Read(stateDir, a.SessionID); a.State == state.Idle && st == state.Done {
			a.State, a.StateSince = st, ts
		}
		addAgent(a)
	}

	var waiting, unsent map[string]int
	if dataDir != "" {
		waiting, unsent = countPending(dataDir, panes)
	}
	projects = make([]agent.Project, 0, len(order))
	for _, s := range order {
		q := *bySession[s]
		q.ReportsWaiting, q.ReportsUnsent = waiting[s], unsent[s]
		for i, a := range q.Agents {
			if !a.Background && perWindow[a.SessionKey+":"+a.WindowIndex] == 1 {
				q.Agents[i].Label = strings.TrimSuffix(a.Label, "."+a.PaneIndex) // alone in its window: no pane suffix
			}
		}
		projects = append(projects, q)
	}
	byName := func(a, b agent.Project) int {
		return cmp.Or(cmp.Compare(a.Session, b.Session), cmp.Compare(a.SessionKey, b.SessionKey))
	}
	slices.SortFunc(projects, byName)
	for key, name := range names {
		if _, ok := bySession[key]; !ok {
			free = append(free, agent.Project{Session: name, SessionKey: key})
		}
	}
	slices.SortFunc(free, byName)
	return projects, free, live, allPanes, nil
}

// paneState classifies an agent by the end of its screen.
func paneState(kind agent.Kind, tail string) state.State {
	if kind == agent.KindCodex {
		return state.FromCodexPane(withoutPanel(tail))
	}
	return state.FromPane(tail)
}

// resolveState settles what the hooks last said (st at ts) against the screen.
func resolveState(st state.State, ts time.Time, paneSt state.State) (state.State, time.Time) {
	switch {
	case st == state.Done && (paneSt == state.Thinking || paneSt == state.Waiting):
		// Working or waiting again without a hook firing: prefer the live pane.
		return paneSt, time.Time{}
	case st == state.Thinking && paneSt == state.Waiting:
		// A visible question/approval prompt always overrides a Thinking hook.
		return state.Waiting, time.Time{}
	case st == state.Unknown || st == state.Idle || (st == state.Thinking && time.Since(ts) > time.Minute):
		if paneSt == state.Idle {
			ts = time.Time{}
		}
		return paneSt, ts
	}
	return st, ts
}

// countPending is the reports of each session (by key) still waiting, and
// typed but not submitted. A worker whose CLI quit has no card, so this reads
// the records, not the agents.
func countPending(dataDir string, panes []pane) (waiting, unsent map[string]int) {
	waiting, unsent = map[string]int{}, map[string]int{}
	session := map[string]string{}
	for _, p := range panes {
		session[strings.TrimPrefix(p.id, "%")] = p.sessionKey
	}
	for key, r := range agent.LoadReports(agent.ReportsDir(dataDir)) {
		s := cmp.Or(session[key], r.SessionKey)
		switch r.Pending {
		case agent.PendingWaiting, agent.PendingTyping:
			waiting[s]++
		case agent.PendingUnsent:
			unsent[s]++
		}
	}
	return waiting, unsent
}

// shownName is the name of p's tab as the user sees it. A Rex tab nobody renamed
// is stored as "Window <end of its id>" and shows the program's title instead.
func shownName(kind agent.Kind, p pane) string {
	if len(p.windowID) < 8 || p.windowName != "Window "+p.windowID[len(p.windowID)-8:] {
		return p.windowName
	}
	cli := string(kind)
	if kind == agent.KindAntigravity {
		cli = "agy"
	}
	return cmp.Or(agentTitle(kind, p.title, "", ""), cli)
}

func agentTitle(kind agent.Kind, paneTitle, windowName, dbTitle string) string {
	if dbTitle != "" {
		return dbTitle
	}
	// Claude titles the pane "<status glyph> <topic>"; keep the topic.
	clean := strings.TrimLeftFunc(paneTitle, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	if kind != agent.KindClaude {
		lc := strings.ToLower(strings.TrimSpace(clean))
		if lc == "" || lc == "agy" || lc == "antigravity" || lc == "gemini" || lc == "codex" {
			return windowName
		}
	}
	return clean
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
