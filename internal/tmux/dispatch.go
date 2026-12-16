package tmux

import (
	"cmp"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Fenho/agent-monitor-go/internal/agent"
)

// Dispatch and Report are the two CLI halves of the orchestrator workflow: the
// orchestrator dispatches a worker into a new window of its session, and the
// worker reports back when done or blocked.

// tmuxOut runs tmux and returns its trimmed stdout, with stderr in the error.
func tmuxOut(args ...string) (string, error) {
	out, err := exec.Command("tmux", args...).Output()
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok && len(ee.Stderr) > 0 {
			err = fmt.Errorf("%w: %s", err, strings.TrimSpace(string(ee.Stderr)))
		}
		return "", fmt.Errorf("tmux %s: %w", args[0], err)
	}
	return strings.TrimSpace(string(out)), nil
}

// sessionPanes lists the pane ids of a session ("=" forces an exact name).
func sessionPanes(session string) ([]string, error) {
	out, err := tmuxOut("list-panes", "-s", "-t", "="+session, "-F", "#{pane_id}")
	return strings.Fields(out), err
}

// workerProtocol is appended to every worker's prompt.
func workerProtocol(exe, name string) string {
	return fmt.Sprintf(`---
You are the worker for task %[2]s, launched by this project's orchestrator into tmux window %[2]s. Work here until the task is done; don't wait for the orchestrator.
- Ask the user directly in this window for decisions that are theirs. Nobody else answers for them.
- Before reporting done, verify with fresh eyes: start a subagent that gets only the plan or acceptance checks and your changes (not your summary of them), and have it try to break the result. Fix what it finds.
- Done: run `+"`%[1]s report done \"<one line: what is done and where the proof is>\"`"+`.
- Stuck after an honest try, or blocked on a decision: run `+"`%[1]s report blocked \"<what you need>\"`"+` and wait.
- If you are resumed with fixes, report again when they are done.
- Your usage can run out at any moment, and another agent then takes over from what is on disk. Commit each step that works (WIP commits are fine), and keep a `+"`## Progress`"+` section at the end of the plan current (PROGRESS.md if there is no plan): what is done, what you are on, what is next, and the decisions you made, with why.
`, exe, name)
}

// Worker is what dispatch launches: the CLI (agy, claude or codex, default agy),
// an optional model, an optional task type for the scorecard, and project MCP
// servers (.mcp.json) the user approved for a claude worker: a new worktree is
// a new path, so Claude would otherwise stop and ask again, and it ignores
// approvals written in the project's own settings files. TrustDir, for agy, is
// a directory to trust for this session only (see agyTrustDir).
type Worker struct {
	CLI, Model, Effort, Type string
	MCP                      []string
	TrustDir                 string
}

// efforts are the levels --effort takes, as the CLIs spell them.
var efforts = []string{"low", "medium", "high", "xhigh", "max"}

var (
	mcpName   = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
	plainWord = regexp.MustCompile(`^[A-Za-z0-9._:-]+$`) // reaches a shell command / a markdown table
)

// workerCommand is the shell command the new window runs. The prompt is read
// from its file inside double quotes, so quotes in the prompt can't break it.
func workerCommand(name, promptFile string, w Worker) (string, error) {
	if strings.Contains(promptFile, "'") {
		return "", fmt.Errorf("prompt file path %q contains a single quote", promptFile)
	}
	if w.Effort != "" && !slices.Contains(efforts, w.Effort) {
		return "", fmt.Errorf("--effort %q: use %s", w.Effort, strings.Join(efforts, ", "))
	}
	for _, v := range []string{w.Model, w.Type} {
		if v != "" && !plainWord.MatchString(v) {
			return "", fmt.Errorf("%q: use letters, digits, . _ : and -", v)
		}
	}
	model := ""
	if w.Model != "" {
		model = " --model " + w.Model
	}
	effort := ""
	if w.Effort != "" {
		effort = " --effort " + w.Effort
	}
	switch w.CLI {
	case "", "agy":
		if len(w.MCP) > 0 {
			return "", fmt.Errorf("--mcp only applies to claude workers; agy uses its own `agy mcp` config")
		}
		trust := ""
		if w.TrustDir != "" {
			trust = fmt.Sprintf(` --settings '{"trustedWorkspaces":["%s"]}'`, w.TrustDir)
		}
		// -i takes the next token as its value, so the prompt must follow it directly.
		// No --remote-control: started together with -i, agy sometimes opens a
		// second conversation for remote control, shows that one, and the prompt
		// never runs (seen live). Type /remote-control in the window instead.
		return fmt.Sprintf(`agy --mode auto%s%s%s -i "$(cat '%s')"`, model, effort, trust, promptFile), nil
	case "codex":
		if len(w.MCP) > 0 {
			return "", fmt.Errorf("--mcp only applies to claude workers")
		}
		if w.Effort != "" {
			effort = fmt.Sprintf(` -c 'model_reasoning_effort="%s"'`, w.Effort)
		}
		return fmt.Sprintf(`codex%s%s -- "$(cat '%s')"`, model, effort, promptFile), nil
	case "claude":
	default:
		return "", fmt.Errorf("--cli %q: use claude, agy or codex", w.CLI)
	}
	settings := ""
	if len(w.MCP) > 0 {
		for _, s := range w.MCP {
			if !mcpName.MatchString(s) {
				return "", fmt.Errorf("MCP server name %q: use letters, digits, - and _", s)
			}
		}
		settings = fmt.Sprintf(` --settings '{"enabledMcpjsonServers":["%s"]}'`, strings.Join(w.MCP, `","`))
	}
	return fmt.Sprintf(`claude --permission-mode auto -n %s%s%s%s "$(cat '%s')"`, shellQuote(name), model, effort, settings, promptFile), nil
}

// agyTrust says whether agy should trust dir for this session: agy trusts
// exact paths only, so a new worktree of a repo the user already trusted in agy
// would stop at its trust prompt. A worktree inherits trust only from such a
// main checkout, for that session only (--settings never writes settings.json).
// commonDir is git's absolute common dir; bare repos (not ending in /.git) get
// no trust. Paths compare case-insensitively: the macOS filesystem does.
func agyTrust(dir, commonDir string, trusted []string) bool {
	if strings.ContainsAny(dir, `'"\`) || strings.IndexFunc(dir, func(r rune) bool { return r < 0x20 || r == 0x7f }) >= 0 {
		return false // dir goes inside single-quoted JSON in a shell command
	}
	if filepath.Base(commonDir) != ".git" {
		return false
	}
	has := func(p string) bool {
		return slices.ContainsFunc(trusted, func(t string) bool { return strings.EqualFold(filepath.Clean(t), filepath.Clean(p)) })
	}
	return !has(dir) && has(filepath.Dir(commonDir))
}

// agyTrustDir returns dir when agyTrust says so, else "": a missing settings
// file or a git failure just means agy shows its prompt as before.
func agyTrustDir(dir string) string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	raw, err := os.ReadFile(filepath.Join(home, ".gemini", "antigravity-cli", "settings.json"))
	if err != nil {
		return ""
	}
	var s struct {
		Trusted []string `json:"trustedWorkspaces"`
	}
	if json.Unmarshal(raw, &s) != nil {
		return ""
	}
	out, err := exec.Command("git", "-C", dir, "rev-parse", "--path-format=absolute", "--git-common-dir").Output()
	if err != nil || !agyTrust(dir, strings.TrimSpace(string(out)), s.Trusted) {
		return ""
	}
	return dir
}

// Dispatch launches a worker for the prompt in a new window of callerPane's
// session and makes callerPane that session's orchestrator. dir is the
// worker's working directory. It writes the worker's record (the report file,
// no status yet) so ship can later score it.
func Dispatch(dataDir, callerPane, name, dir, prompt string, w Worker) (string, error) {
	if w.CLI == "" {
		w.CLI = "agy"
	}
	switch {
	case callerPane == "":
		return "", fmt.Errorf("$TMUX_PANE is not set: run dispatch from a tmux pane")
	case strings.TrimSpace(name) == "":
		return "", fmt.Errorf("usage: agent-monitor dispatch <name> [--dir <path>] [--cli claude|agy|codex] [--model <model>] [--effort <level>] [--type <task type>] [--mcp <server>]... [--prompt-file <path> | < prompt]")
	case strings.TrimSpace(prompt) == "":
		return "", fmt.Errorf("empty prompt: pass --prompt-file or pipe the task prompt on stdin")
	}
	session, err := tmuxOut("display-message", "-p", "-t", callerPane, "#{session_name}")
	if err != nil {
		return "", err
	}
	panes, err := sessionPanes(session)
	if err != nil {
		return "", err
	}
	if err := agent.MarkOrchestrator(filepath.Join(dataDir, "stages"), callerPane, panes); err != nil {
		return "", fmt.Errorf("marking orchestrator: %w", err)
	}
	wins, err := tmuxOut("list-windows", "-t", "="+session, "-F", "#{window_name}")
	if err != nil {
		return "", err
	}
	if slices.Contains(strings.Split(wins, "\n"), name) {
		return "", fmt.Errorf("window %q already exists in session %q", name, session)
	}
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	file := filepath.Join(dataDir, "prompts", fmt.Sprintf("%s-%s-%d.md", safeName(session), safeName(name), time.Now().Unix()))
	if dir == "" {
		if dir, err = os.Getwd(); err != nil {
			return "", err
		}
	} else if dir, err = filepath.Abs(dir); err != nil {
		return "", err
	}
	if w.CLI == "agy" {
		w.TrustDir = agyTrustDir(dir)
	}
	cmd, err := workerCommand(name, file, w)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return "", err
	}
	if err := os.WriteFile(file, []byte(prompt+"\n\n"+workerProtocol(exe, name)), 0o644); err != nil {
		return "", err
	}
	pane, err := tmuxOut("new-window", "-d", "-P", "-F", "#{pane_id}", "-t", "="+session+":", "-n", name, "-c", dir, cmd)
	if err != nil {
		return "", err
	}
	rec := agent.Report{Session: session, Window: name, Task: name, CLI: w.CLI, Model: w.Model, Effort: w.Effort, Type: w.Type, Dispatched: time.Now().Unix()}
	if real, err := filepath.EvalSymlinks(dir); err == nil { // ship may clean this directory up; without a record it never does
		rec.Dir = real
	}
	if err := agent.WriteReport(agent.ReportsDir(dataDir), strings.TrimPrefix(pane, "%"), rec); err != nil {
		return "", fmt.Errorf("worker launched in %s but its record was not written: %w", pane, err)
	}
	return fmt.Sprintf("dispatched %s → %s:%s (%s); it reports back to this pane", name, session, name, pane), nil
}

func safeName(s string) string { return strings.ReplaceAll(s, "/", "_") }

// Handoff restarts worker window name, in the caller's session, on w's CLI and
// model, in the same pane so its dashboard card and record stay. The prompt is
// the worker's original task plus orders to continue from what it left on
// disk: for a worker that ran out of usage or crashed mid-task.
func Handoff(dataDir, callerPane, name string, w Worker) (string, error) {
	if w.CLI == "" {
		w.CLI = "agy"
	}
	switch {
	case callerPane == "":
		return "", fmt.Errorf("$TMUX_PANE is not set: run handoff from a tmux pane")
	case strings.TrimSpace(name) == "":
		return "", fmt.Errorf("usage: agent-monitor handoff <name> [--cli claude|agy|codex] [--model <model>] [--effort <level>]")
	}
	session, err := tmuxOut("display-message", "-p", "-t", callerPane, "#{session_name}")
	if err != nil {
		return "", err
	}
	// list-panes, not display-message: that one falls back to the current pane
	// when the window doesn't exist.
	out, err := tmuxOut("list-panes", "-t", "="+session+":="+name, "-F", "#{pane_id}\t#{pane_current_path}")
	if err != nil {
		return "", fmt.Errorf("no window %q in session %q", name, session)
	}
	pane, dir, _ := strings.Cut(strings.Split(out, "\n")[0], "\t")
	key := strings.TrimPrefix(pane, "%")
	old := agent.ReadReport(agent.ReportsDir(dataDir), key)
	if old == nil {
		return "", fmt.Errorf("window %q has no worker record: dispatch the task instead", name)
	}
	saved, _ := filepath.Glob(filepath.Join(dataDir, "prompts", safeName(session)+"-"+safeName(name)+"-*.md"))
	if len(saved) == 0 {
		return "", fmt.Errorf("no saved prompt for %q in %s", name, filepath.Join(dataDir, "prompts"))
	}
	slices.Sort(saved) // ponytail: names end in a unix time, the same width until 2286
	b, err := os.ReadFile(saved[len(saved)-1])
	if err != nil {
		return "", err
	}
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	file := filepath.Join(dataDir, "prompts", fmt.Sprintf("%s-%s-%d.md", safeName(session), safeName(name), time.Now().Unix()))
	if w.CLI == "agy" {
		w.TrustDir = agyTrustDir(dir)
	}
	cmd, err := workerCommand(name, file, w)
	if err != nil {
		return "", err
	}
	from := strings.TrimSpace(old.CLI + " " + old.Model)
	if err := os.WriteFile(file, []byte(takeoverPrompt(string(b), from)+"\n\n"+workerProtocol(exe, name)), 0o644); err != nil {
		return "", err
	}
	if _, err := tmuxOut("respawn-pane", "-k", "-t", pane, "-c", dir, cmd); err != nil {
		return "", err
	}
	r := *old
	r.CLI, r.Model, r.Effort = handedOff(old.CLI, w.CLI), handedOff(old.Model, w.Model), handedEffort(old.Effort, w.Effort)
	r.Status, r.Msg, r.TS = "", "", time.Time{}
	if err := agent.WriteReport(agent.ReportsDir(dataDir), key, r); err != nil {
		return "", fmt.Errorf("worker restarted in %s but its record was not updated: %w", pane, err)
	}
	return fmt.Sprintf("handed %s from %s to %s in %s:%s (%s)", name, from, strings.TrimSpace(w.CLI+" "+w.Model), session, name, pane), nil
}

// submitDelay is the pause between typing a line and pressing Enter (see tellOrchestrator).
var submitDelay = 1500 * time.Millisecond

const takeoverMark = "The task, as first given:\n\n"

// takeoverPrompt turns a saved worker prompt into the prompt for the agent
// taking over: the original task (without the old protocol, and without an
// earlier takeover's preamble) after orders to continue from the disk.
func takeoverPrompt(saved, from string) string {
	task, _, _ := strings.Cut(saved, "\n\n---\nYou are the worker for task ")
	if i := strings.LastIndex(task, takeoverMark); i >= 0 {
		task = task[i+len(takeoverMark):]
	}
	return "You are taking over this task from a worker (" + from + ") that stopped before finishing: it ran out of usage or crashed. " +
		"Its work is on disk in this directory. First read the plan's Progress section (or PROGRESS.md), then `git log`, `git status` and `git diff`, " +
		"to see what it finished and what it left half-done, and continue from there. Don't redo finished steps, and check any step it didn't commit before building on it.\n\n" +
		takeoverMark + task
}

// handedOff records a handoff in the scorecard: "claude→codex". Same as the
// one now running: unchanged.
func handedOff(from, to string) string {
	switch {
	case from == "":
		return to
	case lastOf(from) == to:
		return from
	}
	return from + "→" + to
}

// handedEffort is handedOff for effort, where empty means the CLI's default:
// that reads "default" in a change and stays empty when it never changed.
func handedEffort(from, to string) string {
	if lastOf(cmp.Or(from, "default")) == cmp.Or(to, "default") {
		return from
	}
	return handedOff(cmp.Or(from, "default"), cmp.Or(to, "default"))
}

// Role is the calling pane's role, so an agent can tell whether to plan and
// dispatch or do the work itself: orchestrator or standing (marked on the
// dashboard or by dispatch), worker (it has a dispatch record), or none.
func Role(dataDir, pane string) (string, error) {
	if pane == "" {
		return "", fmt.Errorf("$TMUX_PANE is not set: run role from a tmux pane")
	}
	switch agent.LoadStages(filepath.Join(dataDir, "stages"))[pane] {
	case agent.Orchestrator:
		return "orchestrator", nil
	case agent.Standing:
		return "standing", nil
	}
	if agent.ReadReport(agent.ReportsDir(dataDir), strings.TrimPrefix(pane, "%")) != nil {
		return "worker", nil
	}
	return "none", nil
}

// CallerPane is the tmux pane this command was run from. Codex runs every
// session's commands in one shared daemon, whose $TMUX_PANE is wherever the
// daemon started, so under Codex it is the pane whose title starts with the
// thread id (tui.terminal_title = ["thread-id", ...] in ~/.codex/config.toml).
func CallerPane() (string, error) {
	id := os.Getenv("CODEX_THREAD_ID")
	if id == "" {
		return os.Getenv("TMUX_PANE"), nil
	}
	out, err := tmuxOut("list-panes", "-a", "-F", "#{pane_id}\t#{pane_title}")
	if err != nil {
		return "", err
	}
	if p := paneForThread(out, id); p != "" {
		return p, nil
	}
	return "", fmt.Errorf("no tmux pane title shows Codex thread %s: put \"thread-id\" first in tui.terminal_title in ~/.codex/config.toml and restart that Codex", id)
}

// paneForThread finds, in "<pane id>\t<title>" lines, the pane whose title
// starts with thread id. Codex shortens the id to its first 29 characters plus
// "...", which still tells live threads apart.
func paneForThread(listing, id string) string {
	for _, l := range strings.Split(listing, "\n") {
		pane, title, _ := strings.Cut(l, "\t")
		if first := codexThreadPrefix(title); first != "" && strings.HasPrefix(id, first) {
			return pane
		}
	}
	return ""
}

// Report records the caller's report for the dashboard and, when its session
// has another pane as orchestrator, types it there.
func Report(dataDir, pane, status, msg string) (string, error) {
	msg = strings.Join(strings.Fields(msg), " ")
	switch {
	case pane == "":
		return "", fmt.Errorf("$TMUX_PANE is not set: run report from a tmux pane")
	case status != agent.StatusDone && status != agent.StatusBlocked:
		return "", fmt.Errorf("usage: agent-monitor report <done|blocked> <message>")
	case msg == "":
		return "", fmt.Errorf("empty message: say what is done or what you need")
	}
	out, err := tmuxOut("display-message", "-p", "-t", pane, "#{session_name}\t#{window_name}")
	if err != nil {
		return "", err
	}
	session, window, _ := strings.Cut(out, "\t")
	key := strings.TrimPrefix(pane, "%")
	r := agent.Report{}
	if old := agent.ReadReport(agent.ReportsDir(dataDir), key); old != nil {
		r = *old // keep the dispatch keys and the round count
	}
	r.Status, r.TS, r.Session, r.Window, r.Msg = status, time.Now(), session, window, msg
	if status == agent.StatusDone {
		r.Rounds++
	} else {
		r.Blocked++
	}
	if err := agent.WriteReport(agent.ReportsDir(dataDir), key, r); err != nil {
		return "", err
	}
	orch, err := tellOrchestrator(dataDir, session, pane, fmt.Sprintf("[report] %s %s: %s", window, status, msg))
	if err != nil {
		return "", err
	}
	if orch == "" {
		return fmt.Sprintf("no orchestrator in %s: report saved for the dashboard", session), nil
	}
	return fmt.Sprintf("reported %s to the orchestrator (%s)", status, orch), nil
}

// orchestratorOf is session's orchestrator pane, or "" when it has none besides pane.
func orchestratorOf(dataDir, session, pane string) (string, error) {
	panes, err := sessionPanes(session)
	if err != nil {
		return "", err
	}
	orch := agent.OrchestratorOf(agent.LoadStages(filepath.Join(dataDir, "stages")), panes)
	if orch == pane {
		return "", nil
	}
	return orch, nil
}

// tellOrchestrator types line into session's orchestrator pane and submits it.
// orch is "" when the session has none besides pane.
func tellOrchestrator(dataDir, session, pane, line string) (orch string, err error) {
	orch, err = orchestratorOf(dataDir, session, pane)
	if err != nil || orch == "" {
		return "", err
	}
	// ponytail: typing into the orchestrator pane can mix with text the user is
	// typing there at that moment.
	if _, err := tmuxOut("send-keys", "-t", orch, "-l", line); err != nil {
		return "", err
	}
	// Claude Code and Codex read an Enter that arrives soon after the typed
	// burst as part of a paste and don't submit. Checked live: Claude Code
	// submits 300ms apart, Codex needs longer (1.5s submits).
	time.Sleep(submitDelay)
	_, err = tmuxOut("send-keys", "-t", orch, "Enter")
	return orch, err
}
