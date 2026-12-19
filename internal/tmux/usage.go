package tmux

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/Fenho/agent-monitor-go/internal/agent"
	"github.com/Fenho/agent-monitor-go/internal/state"
)

// A worker whose CLI stops on a usage limit can't report it, so `watch` spots
// the message on its screen and tells the orchestrator.

// usageLimit matches the message a CLI stops on (Claude Code, Codex, agy), not
// its earlier "you have less than 5% left" warnings. It must open the line (after
// glyphs like ⎿ or ■), so a worker writing about limits mostly doesn't count.
var usageLimit = regexp.MustCompile(`(?i)^\W*(error: )?(` +
	`you.ve (hit|reached) your [^.·]{0,40}?(limit|quota)|you hit your spend cap|` +
	`you.re out of (extra usage|usage credits|credits)|your organization is out of usage credits|` +
	`you have exhausted your quota|(claude )?usage limit reached|(third-party )?quota (limit )?(reached|exceeded)` +
	`)|RESOURCE_EXHAUSTED \(code 429\)`)

// usageLimitLine is the usage-limit message among the last 15 non-empty lines
// of a pane, whitespace squeezed, or "". Higher up it is the worker's own
// output, or a limit that has since reset.
func usageLimitLine(tail string) string {
	lines := strings.Split(tail, "\n")
	for i, n := len(lines)-1, 0; i >= 0 && n < 15; i-- {
		l := strings.Join(strings.Fields(lines[i]), " ")
		if l == "" {
			continue
		}
		// Claude's "fast limit" only pauses fast mode.
		if usageLimit.MatchString(l) && !strings.Contains(l, "fast limit") {
			return l
		}
		n++
	}
	return ""
}

const outOfUsage = "out of usage: "

// NotifyOutOfUsage tells each session's orchestrator, once, about a dispatched
// worker showing a usage-limit message. The record's blocked status is what
// remembers it was told; Handoff, or the worker running again, clears it. The
// Blocked count is not touched: the model didn't get stuck.
// Two scans at once may both send it; rare and harmless.
func NotifyOutOfUsage(dataDir string, projects []agent.Project) error {
	exe, err := workflowExecutable()
	if err != nil {
		return err
	}
	dir := agent.ReportsDir(dataDir)
	var errs []error
	for _, p := range projects {
		for _, a := range p.Agents {
			if a.Report == nil {
				continue
			}
			key := strings.TrimPrefix(a.PaneID, "%")
			// Read again: an earlier send took seconds, and the worker may have reported since.
			r := agent.ReadReport(dir, key)
			if r == nil {
				continue
			}
			told := r.Status == agent.StatusBlocked && strings.HasPrefix(r.Msg, outOfUsage)
			u := *r
			switch {
			case told && a.State == state.Thinking: // resumed without a handoff: report the next run-out too
				u.Status, u.Msg, u.TS = "", "", time.Time{}
				errs = append(errs, agent.WriteReport(dir, key, u))
				continue
			case told || a.OutOfUsage == "":
				continue
			}
			orch, err := orchestratorOf(dataDir, keyOf(a), a.PaneID)
			if err != nil {
				errs = append(errs, err)
				continue
			}
			if orch != "" {
				// Keys sent to a scrolled-up pane run copy-mode commands, and can
				// hang on a prompt: try again next time.
				if mux.busy(orch) {
					continue
				}
			}
			u.Status, u.TS, u.Msg = agent.StatusBlocked, time.Now(), outOfUsage+a.OutOfUsage
			if err := agent.WriteReport(dir, key, u); err != nil {
				errs = append(errs, err)
				continue
			}
			// A handed-off record reads "claude→codex": the last one is running.
			cli, model := lastOf(u.CLI), lastOf(u.Model)
			// <cli> <model> stay blank: the orchestrator picks one with quota left.
			line := fmt.Sprintf(`[report] %s blocked: its CLI (%s) is out of usage: %q. Check its pane, then hand it off: %s handoff %s --cli <cli> --model <model>`,
				a.WindowName, strings.TrimSpace(cli+" "+model), a.OutOfUsage, exe, a.WindowName)
			if _, err := tellOrchestrator(dataDir, keyOf(a), a.PaneID, line); err != nil {
				// Not told: put the record back so the next scan tries again.
				errs = append(errs, err, agent.WriteReport(dir, key, *r))
			}
		}
	}
	return errors.Join(errs...)
}

// keyOf is an agent's session key; a tmux key is the session name.
func keyOf(a agent.Agent) string { return cmp.Or(a.SessionKey, a.Session) }

func lastOf(s string) string {
	parts := strings.Split(s, "→")
	return parts[len(parts)-1]
}

// Watch scans every interval and notifies about workers out of usage, until the
// server goes away (Rex: three failed checks in a row, as it may be restarting).
// Only one runs per data dir: a second returns at once.
// The dashboard can't do this: it is a popup that only runs while on screen.
func Watch(stateDir, dataDir string, interval time.Duration) error {
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return err
	}
	lock, err := os.OpenFile(filepath.Join(dataDir, "watch.lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return err
	}
	defer lock.Close()
	// The kernel drops the lock when the process dies, so none goes stale.
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); errors.Is(err, syscall.EWOULDBLOCK) {
		return nil
	} else if err != nil {
		return err
	}
	var reports resumeCache
	limit := 1
	if mux.Name() == "rex" {
		limit = 3
		reports = make(resumeCache)
	}
	for misses := 0; ; {
		if mux.alive() {
			misses = 0
		} else if misses++; misses >= limit {
			return nil
		} else {
			time.Sleep(interval)
			continue
		}
		projects, _, _, err := scan(mux, stateDir, dataDir, false, reports)
		if err == nil {
			err = NotifyOutOfUsage(dataDir, projects)
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "agent-monitor:", err)
		}
		time.Sleep(interval)
	}
}
