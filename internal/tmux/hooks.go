package tmux

import (
	"encoding/json"
	"io"
	"os/exec"
	"strings"
	"time"
	"unicode"

	"github.com/Fenho/agent-monitor-go/internal/agent"
	"github.com/Fenho/agent-monitor-go/internal/state"
)

// hookPayload covers lifecycle hook JSON delivered on stdin by Claude Code,
// Codex (snake_case), and Antigravity (camelCase).
type hookPayload struct {
	// Claude Code and Codex
	HookEventNameSnake string `json:"hook_event_name"`
	SessionID          string `json:"session_id"`
	NotificationType   string `json:"notification_type"`
	ToolName           string `json:"tool_name"`
	// Antigravity
	HookEventNameCamel string `json:"hookEventName"`
	InvocationNum      *int   `json:"invocationNum"`
	RootConversationID string `json:"rootConversationId"`
	ConversationID     string `json:"conversationId"`
	TerminationReason  string `json:"terminationReason"`
	ToolCall           struct {
		Name string `json:"name"`
	} `json:"toolCall"`
}

// PaneVisible reports whether paneID is currently visible (tmux: in an active
// window of an attached session; Rex: never known, so false).
func PaneVisible(paneID string) bool { return mux.visible(paneID) }

// HandleHook processes a Claude Code, Antigravity, or Codex lifecycle event,
// updates the corresponding state file(s) in stateDir, and returns the JSON
// response body to print on stdout.
// When the event moves a dispatched worker from waiting back to working, the
// wait is added to its record (see addWait).
func HandleHook(stateDir, dataDir, argState string, stdin io.Reader, paneID string) (string, error) {
	key := strings.TrimPrefix(paneID, "%")
	prev, since := state.Read(stateDir, key)
	resp, err := handleHookWith(stateDir, dataDir, argState, stdin, paneID, PaneVisible, time.Now)
	if cur, at := state.Read(stateDir, key); prev != state.Thinking && prev != state.Unknown && cur == state.Thinking {
		addWait(dataDir, key, since, at)
	}
	return resp, err
}

// addWait adds a worker's time out of work (asking the user, or stopped until
// they answer) to its record, so the scorecard can tell working time from
// waiting. Only before its first done report: after that the scorecard counts
// Ready instead. Codex has no hooks installed here, so its waits aren't seen.
func addWait(dataDir, key string, from, to time.Time) {
	dir := agent.ReportsDir(dataDir)
	if dataDir == "" || agent.ReadReport(dir, key) == nil {
		return
	}
	_ = agent.UpdateReport(dir, key, func(r *agent.Report) *agent.Report {
		if r == nil || r.Status == agent.StatusDone {
			return nil
		}
		if d := time.Unix(r.Dispatched, 0); from.Before(d) {
			from = d
		}
		if w := to.Sub(from); w > 0 {
			r.Waited += int64(w.Seconds())
			return r
		}
		return nil
	})
}

func handleHookWith(stateDir, dataDir, argState string, stdin io.Reader, paneID string, isVisible func(string) bool, now func() time.Time) (string, error) {
	var p hookPayload
	if stdin != nil {
		if data, err := io.ReadAll(io.LimitReader(stdin, 1<<20)); err == nil && len(strings.TrimSpace(string(data))) > 0 {
			_ = json.Unmarshal(data, &p)
		}
	}

	resp := "{}"
	var firstErr error
	// Antigravity PreToolUse requires an explicit decision field.
	if p.HookEventNameCamel == "PreToolUse" {
		resp = `{"decision":"allow"}`
	}

	if argState == "codex" {
		if paneID == "" {
			return "", nil
		}
		if p.HookEventNameSnake == "SessionStart" && p.SessionID != "" {
			firstErr = rememberCodexSession(paneID, p.SessionID)
		}
		resp = ""
		argState = ""
	}

	st := classifyHookState(argState, p)
	if st == state.Unknown {
		return resp, nil
	}
	if st == state.Done && paneID != "" && isVisible(paneID) {
		st = state.Idle
	}

	var keys []string
	if paneID != "" {
		keys = append(keys, strings.TrimPrefix(paneID, "%"))
	}
	if p.ConversationID != "" {
		keys = append(keys, p.ConversationID)
	}
	if len(keys) == 0 && p.SessionID != "" {
		keys = append(keys, p.SessionID)
	}

	at := now()
	// Only prompt starts count. A tool or Stop hook in the asking turn must
	// leave waiting me intact, even if the dashboard is closed.
	startsTurn := stateDir != "" && isPaneID(paneID) && p.startsTurn(stateDir, paneID)
	for _, k := range keys {
		if err := state.Write(stateDir, k, st, at); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	// The progress lock can outlast a hook timeout. Publish state first.
	if startsTurn {
		answerProgress(dataDir, paneID, at)
	}
	return resp, firstErr
}

func (p hookPayload) startsTurn(dir, pane string) bool {
	if p.HookEventNameCamel != "PreInvocation" {
		return p.HookEventNameSnake == "UserPromptSubmit"
	}
	// agy calls PreInvocation before each model call, including continuations
	// after tools. Subagents may also inherit the parent terminal.
	if p.RootConversationID != "" && p.RootConversationID != p.ConversationID {
		return false
	}
	if p.InvocationNum != nil {
		return *p.InvocationNum == 0
	}
	// Older payloads can omit the counter. Stop leaves the pane idle or done.
	prev, _ := state.Read(dir, strings.TrimPrefix(pane, "%"))
	return prev == state.Unknown || prev == state.Idle || prev == state.Done
}

// Bind the session to the detected CLI process so restarting Codex in the
// same pane cannot reuse a previous process's conversation.
func rememberCodexSession(paneID, sessionID string) error {
	panePID, err := mux.panePID(paneID)
	if err != nil {
		return err
	}
	pid, kind := snapshotProcs().paneAgent(mux, panePID)
	if kind != agent.KindCodex {
		return nil
	}
	return mux.setOpt(paneID, "codex-session", pid+" "+sessionID)
}

func classifyHookState(argState string, p hookPayload) state.State {
	if argState != "" {
		switch strings.ToLower(strings.TrimSpace(argState)) {
		case "thinking":
			return state.Thinking
		case "waiting":
			return state.Waiting
		case "done":
			return state.Done
		case "idle":
			return state.Idle
		default:
			return state.Unknown
		}
	}

	event := p.HookEventNameCamel
	if event == "" {
		event = p.HookEventNameSnake
	}
	tool := strings.ToLower(p.ToolCall.Name)
	if tool == "" {
		tool = strings.ToLower(p.ToolName)
	}

	switch event {
	case "PermissionRequest":
		return state.Waiting
	case "PreToolUse":
		if tool == "askuserquestion" || tool == "ask_question" || tool == "ask_user_question" || tool == "request_user_input" {
			return state.Waiting
		}
		return state.Thinking
	case "UserPromptSubmit", "PreInvocation", "PostToolUse":
		return state.Thinking
	case "Notification":
		// idle_prompt fires after Stop; keep Done rather than replacing it with Waiting.
		if p.NotificationType == "idle_prompt" {
			return state.Unknown
		}
		return state.Waiting
	case "SessionStart", "SessionEnd", "Interrupt":
		return state.Idle
	case "Stop":
		if p.TerminationReason == "USER_CANCELED" {
			return state.Idle
		}
		return state.Done
	default:
		return state.Unknown
	}
}

// MarkWindowSeen clears Done for all panes in the same tmux window as paneID.
// When no agent is currently Done it returns immediately without spawning tmux.
func MarkWindowSeen(stateDir, paneID string) error {
	doneKeys := state.DoneKeys(stateDir)
	if len(doneKeys) == 0 {
		return nil
	}

	type winPane struct{ id, pid string }
	var wpanes []winPane
	if paneID != "" {
		out, err := exec.Command("tmux", "list-panes", "-t", paneID, "-F", "#{pane_id}\t#{pane_pid}").Output()
		if err == nil {
			for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
				if id, pid, ok := strings.Cut(line, "\t"); ok {
					wpanes = append(wpanes, winPane{id, pid})
				}
			}
		}
		if len(wpanes) == 0 {
			wpanes = []winPane{{id: paneID}}
		}
	} else {
		// No pane given: clear all currently visible panes.
		panes, err := listPanes()
		if err != nil {
			return err
		}
		for _, p := range panes {
			if p.visible {
				wpanes = append(wpanes, winPane{id: p.id, pid: p.pid})
			}
		}
	}

	var keys []string
	for _, wp := range wpanes {
		keys = append(keys, strings.TrimPrefix(wp.id, "%"))
	}
	if err := state.ClearDone(stateDir, keys...); err != nil {
		return err
	}

	// Only inspect Antigravity conversation IDs if any non-numeric (UUID) Done
	// state files still exist (e.g. hooks invoked without TMUX_PANE).
	hasNonNumeric := false
	for _, k := range state.DoneKeys(stateDir) {
		if !isAllDigits(k) && !strings.HasPrefix(k, "block:") { // Rex panes: not a conversation id
			hasNonNumeric = true
			break
		}
	}
	if !hasNonNumeric {
		return nil
	}

	procs := snapshotProcs()
	var agyPIDs []string
	for _, wp := range wpanes {
		if wp.pid == "" {
			continue
		}
		if apid, kind := procs.paneAgent(mux, wp.pid); kind == agent.KindAntigravity {
			agyPIDs = append(agyPIDs, apid)
		}
	}
	if len(agyPIDs) == 0 {
		return nil
	}
	var convKeys []string
	ids, _ := agyConversationIDs(agyPIDs)
	for _, id := range ids {
		convKeys = append(convKeys, id)
	}
	return state.ClearDone(stateDir, convKeys...)
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if !unicode.IsDigit(r) {
			return false
		}
	}
	return true
}
