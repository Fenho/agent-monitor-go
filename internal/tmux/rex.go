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

type rexProcessResp struct {
	Child      *rexProc `json:"child"`
	Foreground *rexProc `json:"foreground"`
}

// process is what runs in a block: the program Rex started, and the one in the
// foreground (e.g. what a shell runs). A block whose program exited has neither.
func process(id string) (child, fg rexProc, err error) {
	var p rexProcessResp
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

func fillPaneProcess(p *pane, child, fg rexProc) {
	if fg.Name == "codex" || fg.Name == "agy" {
		if owner, ok := foregroundIdentity(fg.PID); ok && owner.name == fg.Name {
			p.owner = owner
		}
	}
	p.pid, p.command, p.path = fg.pid(), fg.Name, fg.Cwd
	if p.path == "" {
		p.path = child.Cwd
	}
}

func (r rexMux) Name() string { return "rex" }

// rexScanScript runs in `rex do -s <session> -e ... --args ... --json` to read
// one session's view, terminal blocks' process/title, and (for Scan) the last
// 60 lines of each terminal block's screen in a single CLI round trip.
// Kept comment-free because newlines are collapsed to spaces for -e.
const rexScanScript = `
local sid = rex.args.session_id
local with_screens = rex.args.screens == true
local function tail60(c)
  if type(c) ~= "string" then return "" end
  local e = #c
  while e > 0 do
    local b = c:byte(e)
    if b == 32 or b == 9 or b == 10 or b == 13 or b == 11 or b == 12 then
      e = e - 1
    else
      break
    end
  end
  local s = 1
  while s <= e do
    local b = c:byte(s)
    if b == 32 or b == 9 or b == 10 or b == 13 or b == 11 or b == 12 then
      s = s + 1
    else
      break
    end
  end
  local p = e
  local nl = 0
  while p >= s do
    if c:byte(p) == 10 then
      nl = nl + 1
      if nl == 60 then
        s = p + 1
        break
      end
    end
    p = p - 1
  end
  return c:sub(s, e)
end
local function pick_proc(p)
  if type(p) ~= "table" then return nil end
  return {pid = p.pid, name = p.name, cwd = p.cwd}
end
local function is_array(t)
  return type(t) == "table" and (next(t) == nil or t[1] ~= nil)
end
local v, ve = rex.call("session.view", {session_id = sid})
if ve or type(v) ~= "table" or type(v.session_id) ~= "string" or v.session_id == "" then
  return {ok = false, error = tostring(ve or "invalid session view")}
end
if not is_array(v.windows) then
  return {ok = false, error = "invalid windows"}
end
local blocks = {}
local n = 0
for wi, w in ipairs(v.windows) do
  if type(w) ~= "table" or not is_array(w.layers) then
    return {ok = false, error = "invalid layers"}
  end
  local pi = 0
  for _, l in ipairs(w.layers) do
    if type(l) ~= "table" or not is_array(l.blocks) then
      return {ok = false, error = "invalid blocks"}
    end
    for _, b in ipairs(l.blocks) do
      if type(b) ~= "table" then
        return {ok = false, error = "invalid block"}
      end
      if b.creator_name == "com.superlogical.terminal" then
        n = n + 1
        local entry = {
          block_id = b.block_id,
          window_index = wi,
          window_id = w.window_id,
          window_label = w.label,
          pane_index = pi,
        }
        pi = pi + 1
        local pr, pe = rex.call("block.method", {session_id = sid, block_id = b.block_id, method = "process"})
        if pe then
          entry.process_err = tostring(pe)
        elseif type(pr) ~= "table" then
          entry.process_err = "invalid process response"
        else
          entry.process = {ok = true, child = pick_proc(pr.child), foreground = pick_proc(pr.foreground)}
          local tr, te = rex.call("block.method", {session_id = sid, block_id = b.block_id, method = "title"})
          if te then
            entry.title_err = tostring(te)
          elseif type(tr) == "table" and (tr.title == nil or type(tr.title) == "string") then
            entry.title = tr.title or ""
          else
            entry.title_err = "invalid title response"
          end
          if with_screens and not entry.title_err then
            local fr, fe = rex.call("block.method", {session_id = sid, block_id = b.block_id, method = "format", args = {format = "text", trim = true}})
            if fe then
              entry.screen_err = tostring(fe)
            elseif type(fr) == "table" and (fr.content == nil or type(fr.content) == "string") then
              entry.screen = tail60(fr.content or "")
            else
              entry.screen_err = "invalid format response"
            end
          end
        end
        blocks[n] = entry
      end
    end
  end
end
local out = {ok = true, session_id = v.session_id, label = v.label or "", block_count = n}
if n > 0 then out.blocks = blocks end
return out
`

var rexScanLua = strings.Join(strings.FieldsFunc(rexScanScript, func(r rune) bool { return r == '\n' }), " ")

type rexScriptBlock struct {
	BlockID     string          `json:"block_id"`
	WindowIndex int             `json:"window_index"`
	WindowID    string          `json:"window_id"`
	WindowLabel string          `json:"window_label"`
	PaneIndex   int             `json:"pane_index"`
	Process     *rexProcessResp `json:"process"`
	ProcessErr  string          `json:"process_err"`
	Title       string          `json:"title"`
	TitleErr    string          `json:"title_err"`
	Screen      *string         `json:"screen"`
	ScreenErr   string          `json:"screen_err"`
}

type rexScriptResp struct {
	OK         bool             `json:"ok"`
	Error      string           `json:"error"`
	SessionID  string           `json:"session_id"`
	Label      string           `json:"label"`
	BlockCount *int             `json:"block_count"`
	Blocks     []rexScriptBlock `json:"blocks"`
}

// errRexBlockGone signals that Rex reported a block missing from its session
// between viewing the session and reading that block. Because the block may
// have moved to another session rather than closed, loadPanes discards the
// whole read and reads all sessions once more, failing if a block is still gone.
var errRexBlockGone = errors.New("rex block gone")

// isRexBlockGone reports whether errMsg is Rex saying a block is missing from
// the targeted session.
func isRexBlockGone(errMsg string) bool {
	s := strings.ToLower(errMsg)
	if strings.Contains(s, "block not found") {
		return true
	}
	return strings.Contains(s, "block target") && strings.Contains(s, "not found")
}

func lastLines(out string, n int) string {
	lines := strings.Split(out, "\n")
	return strings.Join(lines[max(0, len(lines)-n):], "\n") + "\n"
}

func scanSessionScript(sid string, withScreens bool) (string, []pane, error) {
	args, err := json.Marshal(struct {
		SessionID string `json:"session_id"`
		Screens   bool   `json:"screens"`
	}{SessionID: sid, Screens: withScreens})
	if err != nil {
		return "", nil, err
	}
	var resp rexScriptResp
	if err := rexJSON(&resp, "do", "-s", sid, "-e", rexScanLua, "--args", string(args), "--json"); err != nil {
		return "", nil, err
	}
	if !resp.OK || resp.SessionID == "" || resp.SessionID != sid || resp.BlockCount == nil || *resp.BlockCount != len(resp.Blocks) {
		return "", nil, fmt.Errorf("rex do %s: %s", sid, cmp.Or(resp.Error, "unreadable response"))
	}
	panes := make([]pane, 0, len(resp.Blocks))
	for _, b := range resp.Blocks {
		if b.BlockID == "" || b.WindowIndex <= 0 || b.PaneIndex < 0 {
			return "", nil, fmt.Errorf("rex do %s: invalid block entry", sid)
		}
		if b.ProcessErr != "" {
			if isRexBlockGone(b.ProcessErr) {
				return "", nil, fmt.Errorf("%w: %s process %s: %s", errRexBlockGone, sid, b.BlockID, b.ProcessErr)
			}
			return "", nil, fmt.Errorf("rex do %s process %s: %s", sid, b.BlockID, b.ProcessErr)
		}
		if b.TitleErr != "" {
			if isRexBlockGone(b.TitleErr) {
				return "", nil, fmt.Errorf("%w: %s title %s: %s", errRexBlockGone, sid, b.BlockID, b.TitleErr)
			}
			return "", nil, fmt.Errorf("rex do %s title %s: %s", sid, b.BlockID, b.TitleErr)
		}
		if b.ScreenErr != "" {
			if isRexBlockGone(b.ScreenErr) {
				return "", nil, fmt.Errorf("%w: %s format %s: %s", errRexBlockGone, sid, b.BlockID, b.ScreenErr)
			}
			return "", nil, fmt.Errorf("rex do %s format %s: %s", sid, b.BlockID, b.ScreenErr)
		}
		if b.Process == nil {
			return "", nil, fmt.Errorf("rex do %s: missing process for %s", sid, b.BlockID)
		}
		if withScreens && b.Screen == nil {
			return "", nil, fmt.Errorf("rex do %s: missing screen for %s", sid, b.BlockID)
		}
		p := pane{
			id:          b.BlockID,
			session:     resp.Label,
			sessionKey:  resp.SessionID,
			windowIndex: strconv.Itoa(b.WindowIndex),
			windowID:    b.WindowID,
			windowName:  b.WindowLabel,
			paneIndex:   strconv.Itoa(b.PaneIndex),
			title:       b.Title,
		}
		var child, fg rexProc
		if b.Process.Child != nil {
			child = *b.Process.Child
		}
		if b.Process.Foreground != nil {
			fg = *b.Process.Foreground
		}
		fillPaneProcess(&p, child, fg)
		if withScreens {
			p.screen = lastLines(*b.Screen, 60)
			p.hasScreen = true
		}
		panes = append(panes, p)
	}
	return resp.Label, panes, nil
}

func loadSessionLegacy(sid string) (string, []pane, error) {
	s, err := inspectSession(sid)
	if err != nil {
		return "", nil, err
	}
	blocks := s.panes()
	errs := make([]error, len(blocks))
	var wg sync.WaitGroup
	for i := range blocks {
		wg.Add(1)
		go func(i int, p *pane) {
			defer wg.Done()
			var proc rexProcessResp
			if err := rexJSON(&proc, "block", "call", "process", "-s", sid, "-b", p.id); err != nil {
				if isRexBlockGone(err.Error()) {
					errs[i] = fmt.Errorf("%w: %w", errRexBlockGone, err)
					return
				}
				errs[i] = err
				return
			}
			var child, fg rexProc
			if proc.Child != nil {
				child = *proc.Child
			}
			if proc.Foreground != nil {
				fg = *proc.Foreground
			}
			fillPaneProcess(p, child, fg)
			var t struct{ Title string }
			if err := rexJSON(&t, "block", "call", "title", "-s", sid, "-b", p.id); err != nil && isRexBlockGone(err.Error()) {
				errs[i] = fmt.Errorf("%w: %w", errRexBlockGone, err)
				return
			}
			p.title = t.Title
		}(i, &blocks[i])
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		return "", nil, err
	}
	return s.Label, blocks, nil
}

func (r rexMux) scanPanes() ([]pane, error) { return r.loadPanes(true) }
func (r rexMux) listPanes() ([]pane, error) { return r.loadPanes(false) }

// loadPanes fails unless every session could be read: callers prune the
// records of panes it doesn't list. Each session runs one batched `rex do`
// script and falls back to `session inspect` + per-block calls on failure.
// When any block is reported gone, the whole read is discarded and all
// sessions are read once more; if a block is still gone, the scan fails.
func (r rexMux) loadPanes(withScreens bool) ([]pane, error) {
	panes, err := r.loadPanesOnce(withScreens)
	if errors.Is(err, errRexBlockGone) {
		panes, err = r.loadPanesOnce(withScreens)
	}
	return panes, err
}

func (r rexMux) loadPanesOnce(withScreens bool) ([]pane, error) {
	var ls struct{ Sessions []rexSession }
	if err := rexJSON(&ls, "ls", "--json"); err != nil {
		return nil, err
	}
	labels := make([]string, len(ls.Sessions))
	bySession := make([][]pane, len(ls.Sessions))
	errs := make([]error, len(ls.Sessions))
	var wg sync.WaitGroup
	for i, s := range ls.Sessions {
		wg.Add(1)
		go func(i int, sid string) {
			defer wg.Done()
			label, ps, err := scanSessionScript(sid, withScreens)
			if err != nil && !errors.Is(err, errRexBlockGone) {
				label, ps, err = loadSessionLegacy(sid)
			}
			labels[i], bySession[i], errs[i] = label, ps, err
		}(i, s.ID)
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	var panes []pane
	for i, s := range ls.Sessions {
		blocks := bySession[i]
		if len(blocks) == 0 && r.withoutTerminal != nil {
			*r.withoutTerminal = append(*r.withoutTerminal, agent.Project{Session: labels[i], SessionKey: s.ID})
		}
		panes = append(panes, blocks...)
	}
	sessionsMu.Lock()
	for _, p := range panes {
		sessionOf[p.id] = p.sessionKey
	}
	sessionsMu.Unlock()
	codex := agent.ReadKV(r.optFile("codex-session"))
	for i := range panes {
		panes[i].codexSession = codex[panes[i].id]
	}
	return panes, nil
}

// capture is the end of a block's screen, used for single-block reads and when
// a session falls back from the batched scan script.
func (r rexMux) capture(id string) string {
	out, _ := blockOut("", id, "capture", "--trim")
	return lastLines(out, 60)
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
