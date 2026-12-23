package tmux

import (
	"cmp"
	"encoding/json"
	"errors"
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

// Match the installed allow rules even on systems where Executable resolves links.
func workflowExecutable() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	link := filepath.Join(os.Getenv("HOME"), ".local", "bin", "agent-monitor")
	if a, e := os.Stat(link); e == nil {
		if b, e := os.Stat(exe); e == nil && os.SameFile(a, b) {
			return link, nil
		}
	}
	return exe, nil
}

// workerProtocol is appended to every worker's prompt.
func workerProtocol(exe, name, typ string) string {
	if typ == "plan" {
		return fmt.Sprintf(`---
You are the worker for task %[2]s (a planner), launched by this project's orchestrator into %[3]s window %[2]s. Your deliverable is a plan the user approved, not code. Work here until the user says yes; don't wait for the orchestrator.
- Talk the idea through with the user in this window. Question the proposal, read the code, ask only what is theirs to decide, and recommend an answer with each question.
- Write only the plan file the task names. Never build, never launch workers, never run a git command that changes anything, and never commit unless the task says plans are tracked.
- The plan holds: goal, why, decisions, acceptance checks, proof lines, a `+"`"+`Touches:`+"`"+` line (existing repo-relative paths, comma separated), a `+"`"+`New:`+"`"+` line (paths the plan creates, or `+"`"+`none`+"`"+`), a `+"`"+`Base:`+"`"+` line (bare SHA of origin/main now) and a `+"`"+`Status:`+"`"+` line (`+"`"+`draft`+"`"+` until the yes; then, with the approved brief, `+"`"+`approved`+"`"+`). Before the brief, read the other plans and running work for overlap and say what you found.
- Run the council on the draft (the council skill). Put its table and your answers in the plan.
- Whenever you start background work (council seats, a subagent) or a step that takes more than a minute, tell the user in one line what you are waiting on and keep them posted. Never go silent in this window.
- When the council or the subagent changes or adds a decision the user hasn't seen, tell the user those changes in this window and let them object before you write the brief. The brief must not be where they first meet a decision.
- Before the brief, start a subagent that gets only the plan (not your summary) and tries to break it: unclear or unverifiable checks, contradictions, missing decisions. Fix what it finds.
- Show the one-screen brief and get an explicit yes from the user in this window, then put the approved brief in the plan. After the yes, change nothing but that; any later change to scope, decisions or proof needs a new yes. Without a yes you are not done.
- Done: run `+"`"+`%[1]s report done "<one line: plan approved, path>"`+"`"+`.
- Blocked on a decision you can't take to the user: run `+"`"+`%[1]s report blocked "<what you need>"`+"`"+` and wait.
- If the task says the plan is already launched, a builder is running on it and you are a successor planner: read the whole plan first (it holds the decisions and why), change only what the user asks, add each change to a `+"`"+`## Change after launch`+"`"+` section saying exactly what differs for the builder, get the user's yes on it, then report done. Never edit the builder's code or window.
- Your usage can run out at any moment, and another agent then takes over from what is on disk. After each decision the user takes, record it in a `+"`"+`## Planning progress`+"`"+` section at the end of the plan: what is done, what you are on, what is next, and the decisions made, with why.
`, exe, name, mux.Name())
	}
	return fmt.Sprintf(`---
You are the worker for task %[2]s, launched by this project's orchestrator into %[3]s window %[2]s. Work here until the task is done; don't wait for the orchestrator.
- Ask the user directly in this window for decisions that are theirs. Nobody else answers for them.
- Before reporting done, verify with fresh eyes: start a subagent that gets only the plan or acceptance checks and your changes (not your summary of them), and have it try to break the result. Fix what it finds.
- Done: run `+"`%[1]s report done \"<one line: what is done and where the proof is>\"`"+`.
- Stuck after an honest try, or blocked on a decision: run `+"`%[1]s report blocked \"<what you need>\"`"+` and wait.
- If you are resumed with fixes, report again when they are done.
- Your usage can run out at any moment, and another agent then takes over from what is on disk. Commit each step that works (WIP commits are fine), and keep a `+"`## Progress`"+` section at the end of the plan current (PROGRESS.md if there is no plan): what is done, what you are on, what is next, and the decisions you made, with why.
`, exe, name, mux.Name())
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
		// never runs (seen live). agyRemoteControl turns it on afterwards.
		// "command" skips a user's agy shell function, which may add that flag.
		return fmt.Sprintf(`command agy --mode auto%s%s%s -i "$(cat '%s')"`, model, effort, trust, promptFile), nil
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
		return "", errNoPane("dispatch")
	case strings.TrimSpace(name) == "":
		return "", fmt.Errorf("usage: agent-monitor dispatch <name> [--dir <path>] [--cli claude|agy|codex] [--model <model>] [--effort <level>] [--type <task type>] [--mcp <server>]... [--prompt-file <path> | < prompt]")
	case strings.TrimSpace(prompt) == "":
		return "", fmt.Errorf("empty prompt: pass --prompt-file or pipe the task prompt on stdin")
	}
	if r := agent.ReadReport(agent.ReportsDir(dataDir), strings.TrimPrefix(callerPane, "%")); r != nil && r.Type == "plan" && agent.LoadStages(filepath.Join(dataDir, "stages"))[callerPane] != agent.Orchestrator {
		return "", fmt.Errorf("planners don't launch workers; report done with the plan.")
	}
	if w.Type == "plan" && (!strings.HasPrefix(name, "plan-") || name == "plan-") {
		return "", fmt.Errorf("planner window name must be plan-<task>")
	}
	key, session, err := mux.sessionOf(callerPane)
	if err != nil {
		return "", err
	}
	panes, err := mux.sessionPanes(key)
	if err != nil {
		return "", err
	}
	if err := agent.MarkOrchestrator(filepath.Join(dataDir, "stages"), callerPane, panes); err != nil {
		return "", fmt.Errorf("marking orchestrator: %w", err)
	}
	wins, err := mux.windowNames(key)
	if err != nil {
		return "", err
	}
	if slices.Contains(wins, name) {
		return "", fmt.Errorf("window %q already exists in session %q", name, session)
	}
	exe, err := workflowExecutable()
	if err != nil {
		return "", err
	}
	file := filepath.Join(dataDir, "prompts", fmt.Sprintf("%s-%s-%d.md", safeName(key), safeName(name), time.Now().Unix()))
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
	if err := os.WriteFile(file, []byte(prompt+"\n\n"+workerProtocol(exe, name, w.Type)), 0o644); err != nil {
		return "", err
	}
	started := time.Now().Unix()
	pane, err := mux.newWindow(key, name, dir, cmd)
	if err != nil {
		return "", err
	}
	startWatch()
	rec := agent.Report{Session: session, Window: name, Task: name, CLI: w.CLI, Model: w.Model, Effort: w.Effort, Type: w.Type, Dispatched: started}
	if mux.Name() == "rex" {
		mergeStartupReport(&rec, agent.ReadReport(agent.ReportsDir(dataDir), pane))
	}
	if real, err := filepath.EvalSymlinks(dir); err == nil { // ship may clean this directory up; without a record it never does
		rec.Dir = real
	}
	if err := agent.WriteReport(agent.ReportsDir(dataDir), strings.TrimPrefix(pane, "%"), rec); err != nil {
		return "", fmt.Errorf("worker launched in %s but its record was not written: %w", pane, err)
	}
	return fmt.Sprintf("dispatched %s → %s:%s (%s); it reports back to this pane", name, session, name, pane) + remoteControlNote(w.CLI, pane), nil
}

// The new Rex worker can already report while we verify startup. Keep its
// message and add its counts to the previous worker's on handoff.
func mergeStartupReport(rec, early *agent.Report) {
	if early == nil {
		return
	}
	rec.Status, rec.Msg, rec.TS = early.Status, early.Msg, early.TS
	rec.Rounds += early.Rounds
	rec.Blocked += early.Blocked
	rec.Waited += early.Waited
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
		return "", errNoPane("handoff")
	case strings.TrimSpace(name) == "":
		return "", fmt.Errorf("usage: agent-monitor handoff <name> [--cli claude|agy|codex] [--model <model>] [--effort <level>]")
	}
	skey, session, err := mux.sessionOf(callerPane)
	if err != nil {
		return "", err
	}
	pane, dir, err := mux.findWindow(skey, name)
	if err != nil || pane == "" {
		return "", fmt.Errorf("no window %q in session %q", name, session)
	}
	key := strings.TrimPrefix(pane, "%")
	old := agent.ReadReport(agent.ReportsDir(dataDir), key)
	if old == nil {
		return "", fmt.Errorf("window %q has no worker record: dispatch the task instead", name)
	}
	// A prefix glob for plan-foo would also pick up plan-foo-bar.
	promptDir := filepath.Join(dataDir, "prompts")
	entries, err := os.ReadDir(promptDir)
	if err != nil && !os.IsNotExist(err) {
		return "", err
	}
	prefix := safeName(skey) + "-" + safeName(name) + "-"
	pattern := regexp.MustCompile("^" + regexp.QuoteMeta(prefix) + `[0-9]+\.md$`)
	var saved string
	for _, entry := range entries { // sorted by name, Unix times have equal width until 2286
		if pattern.MatchString(entry.Name()) {
			saved = entry.Name()
		}
	}
	if saved == "" {
		return "", fmt.Errorf("no saved prompt for %q in %s", name, promptDir)
	}
	b, err := os.ReadFile(filepath.Join(promptDir, saved))
	if err != nil {
		return "", err
	}
	exe, err := workflowExecutable()
	if err != nil {
		return "", err
	}
	file := filepath.Join(dataDir, "prompts", fmt.Sprintf("%s-%s-%d.md", safeName(skey), safeName(name), time.Now().Unix()))
	if w.CLI == "agy" {
		w.TrustDir = agyTrustDir(dir)
	}
	cmd, err := workerCommand(name, file, w)
	if err != nil {
		return "", err
	}
	from := strings.TrimSpace(old.CLI + " " + old.Model)
	if err := os.WriteFile(file, []byte(takeoverPrompt(string(b), from, old.Type)+"\n\n"+workerProtocol(exe, name, old.Type)), 0o644); err != nil {
		return "", err
	}
	nu, early, rerr := mux.restart(pane, dir, cmd)
	if nu == "" {
		return "", rerr
	}
	pane, key = nu, strings.TrimPrefix(nu, "%")
	startWatch()
	r := *old
	r.CLI, r.Model, r.Effort = handedOff(old.CLI, w.CLI), handedOff(old.Model, w.Model), handedEffort(old.Effort, w.Effort)
	r.Status, r.Msg, r.TS = "", "", time.Time{}
	mergeStartupReport(&r, early)
	if err := agent.WriteReport(agent.ReportsDir(dataDir), key, r); err != nil {
		return "", fmt.Errorf("worker restarted in %s but its record was not updated: %w", pane, err)
	}
	if rerr != nil {
		return "", rerr
	}
	return fmt.Sprintf("handed %s from %s to %s in %s:%s (%s)", name, from, strings.TrimSpace(w.CLI+" "+w.Model), session, name, pane) + remoteControlNote(w.CLI, pane), nil
}

// agyWait is how long a launch waits for agy to open its conversation, and
// agySettle the pause after that: agy drops keys typed as it opens (seen live).
var agyWait, agySettle = 15 * time.Second, 2 * time.Second

const remoteControlCmd = "/remote-control"

// remoteControlNote turns remote control on for an agy just launched in pane,
// and returns what to add to the launch line when it could not.
func remoteControlNote(cli, pane string) string {
	if cli != "agy" || agyRemoteControl(pane) {
		return ""
	}
	return "; remote control is off: type " + remoteControlCmd + " in its window"
}

// agyRemoteControl types /remote-control into the agy running in pane, once its
// conversation is open. Enter is sent only when the command shows in agy's
// input box: at a permission prompt Enter would approve the command.
func agyRemoteControl(pane string) bool {
	var pid string
	for deadline := time.Now().Add(agyWait); ; time.Sleep(200 * time.Millisecond) {
		if pid = conversingAgy(pane); pid != "" {
			break
		}
		if time.Now().After(deadline) {
			return false
		}
	}
	time.Sleep(agySettle)
	if conversingAgy(pane) != pid {
		return false
	}
	typed, err := mux.typeText(pane, remoteControlCmd)
	if err != nil {
		return false
	}
	time.Sleep(submitDelay)
	if conversingAgy(pane) != pid || !inAgyInput(mux.capture(pane), remoteControlCmd) {
		return false
	}
	return mux.enter(pane, typed) == nil
}

// conversingAgy is the pid of the agy in pane's foreground once it has a
// conversation open, else "".
func conversingAgy(pane string) string {
	root, err := mux.panePID(pane)
	if err != nil {
		return ""
	}
	pid, kind := snapshotProcs().paneAgent(mux, root)
	if kind != agent.KindAntigravity || !foreground(pid) {
		return ""
	}
	if ids, _ := agyConversationIDs([]string{pid}); ids[pid] == "" {
		return ""
	}
	return pid
}

// inAgyInput says whether agy's input box, between two rules at the bottom of
// screen, holds exactly text.
func inAgyInput(screen, text string) bool {
	lines := strings.Split(strings.TrimRight(screen, " \n"), "\n")
	rule := func(s string) bool { s = strings.TrimSpace(s); return s != "" && strings.Trim(s, "─") == "" }
	for i := max(1, len(lines)-10); i < len(lines)-1; i++ {
		if strings.TrimSpace(lines[i]) == "> "+text && rule(lines[i-1]) && rule(lines[i+1]) {
			return true
		}
	}
	return false
}

// submitDelay is the pause between typing a line and pressing Enter (see tellOrchestrator).
var submitDelay = 1500 * time.Millisecond

const takeoverMark = "The task, as first given:\n\n"

// takeoverPrompt turns a saved worker prompt into the prompt for the agent
// taking over: the original task (without the old protocol, and without an
// earlier takeover's preamble) after orders to continue from the disk.
func takeoverPrompt(saved, from, typ string) string {
	task, _, _ := strings.Cut(saved, "\n\n---\nYou are the worker for task ")
	if i := strings.LastIndex(task, takeoverMark); i >= 0 {
		task = task[i+len(takeoverMark):]
	}
	if typ == "plan" {
		return "You are taking over planning from " + from + ". Read the plan file's ## Planning progress section and resume from the conversation state recorded there. Continue with the user in this window.\n\n" + takeoverMark + task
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
		return "", errNoPane("role")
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

// CallerPane is the pane this command was run from: $TMUX_PANE or $REX_BLOCK.
// Codex runs every session's commands in one shared daemon, whose environment
// is wherever the daemon started, so under Codex it is the pane whose title
// starts with the thread id (tui.terminal_title = ["thread-id", ...] in
// ~/.codex/config.toml), in either backend; see ThreadPane.
func CallerPane() (string, error) {
	id := os.Getenv("CODEX_THREAD_ID")
	if id == "" {
		if mux.Name() == "rex" {
			return os.Getenv("REX_BLOCK"), nil
		}
		return os.Getenv("TMUX_PANE"), nil
	}
	if p := ThreadPane(id); p != "" {
		return p, nil
	}
	return "", fmt.Errorf("no pane title shows Codex thread %s: put \"thread-id\" first in tui.terminal_title in ~/.codex/config.toml and restart that Codex", id)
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
		return "", errNoPane("report")
	case status != agent.StatusDone && status != agent.StatusBlocked:
		return "", fmt.Errorf("usage: agent-monitor report <done|blocked> <message>")
	case msg == "":
		return "", fmt.Errorf("empty message: say what is done or what you need")
	}
	skey, session, window, err := mux.locate(pane)
	if err != nil {
		return "", err
	}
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
	orch, err := tellOrchestrator(dataDir, skey, pane, fmt.Sprintf("[report] %s %s: %s", window, status, msg))
	if err != nil && !errors.Is(err, errNotAgent) {
		return "", err
	}
	if errors.Is(err, errNotAgent) {
		return fmt.Sprintf("the orchestrator in %s (%s) runs no agent now: report saved for the dashboard", session, orch), nil
	}
	if orch == "" {
		return fmt.Sprintf("no orchestrator in %s: report saved for the dashboard", session), nil
	}
	return fmt.Sprintf("reported %s to the orchestrator (%s)", status, orch), nil
}

// orchestratorOf is the orchestrator pane of session key, or "" when it has none besides pane.
func orchestratorOf(dataDir, key, pane string) (string, error) {
	panes, err := mux.sessionPanes(key)
	if err != nil {
		return "", err
	}
	orch := agent.OrchestratorOf(agent.LoadStages(filepath.Join(dataDir, "stages")), panes)
	if orch == pane {
		return "", nil
	}
	return orch, nil
}

// tellOrchestrator types line into the orchestrator pane of session key and
// submits it. orch is "" when the session has none besides pane. Under Rex,
// when no agent runs there (a shell would run the line) it returns orch and
// errNotAgent, untyped.
func tellOrchestrator(dataDir, key, pane, line string) (orch string, err error) {
	orch, err = orchestratorOf(dataDir, key, pane)
	if err != nil || orch == "" {
		return "", err
	}
	// ponytail: typing into the orchestrator pane can mix with text the user is
	// typing there at that moment.
	pid, err := mux.typeText(orch, line)
	if err != nil {
		return orch, err
	}
	// Claude Code and Codex read an Enter that arrives soon after the typed
	// burst as part of a paste and don't submit. Checked live: Claude Code
	// submits 300ms apart, Codex needs longer (1.5s submits).
	time.Sleep(submitDelay)
	return orch, mux.enter(orch, pid)
}
