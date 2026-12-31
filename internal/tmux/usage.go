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

// usageLimitOf returns the usage-limit message on tail for kind, stripping any
// Codex side panel so a file shown beside the chat doesn't look like a limit.
func usageLimitOf(kind agent.Kind, tail string) string {
	if kind == agent.KindCodex {
		tail = withoutPanel(tail)
	}
	return usageLimitLine(tail)
}

const outOfUsage = "out of usage: "

// NotifyOutOfUsage leaves a report, once, for the orchestrator of each
// dispatched worker showing a usage-limit message. The record's blocked status
// is what remembers it was told; Handoff, or the worker running again, clears
// it. The Blocked count is not touched: the model didn't get stuck.
// It also starts Deliver when any report is waiting, in case it died.
func NotifyOutOfUsage(dataDir string, projects []agent.Project) error {
	dir := agent.ReportsDir(dataDir)
	var errs []error
	for _, p := range projects {
		for _, a := range p.Agents {
			if a.Report == nil || (a.OutOfUsage == "" && !toldOutOfUsage(a.Report)) {
				continue
			}
			// The scan is a moment old: the worker may have reported since.
			errs = append(errs, agent.UpdateReport(dir, strings.TrimPrefix(a.PaneID, "%"), func(r *agent.Report) *agent.Report {
				switch {
				case r == nil:
					return nil
				case toldOutOfUsage(r) && a.State == state.Thinking: // resumed without a handoff: report the next run-out too
					clearReport(r)
					return r
				case toldOutOfUsage(r) || a.OutOfUsage == "":
					return nil
				}
				now := time.Now()
				r.Status, r.TS, r.Msg = agent.StatusBlocked, now, outOfUsage+a.OutOfUsage
				r.Session, r.SessionKey, r.Window = a.Session, keyOf(a), a.WindowName
				r.Pending, r.PendingAt = agent.PendingWaiting, now.UnixNano()
				return r
			}))
		}
	}
	if undelivered(dataDir) {
		startDeliver(mux.Name())
	}
	return errors.Join(errs...)
}

func toldOutOfUsage(r *agent.Report) bool {
	return r.Status == agent.StatusBlocked && strings.HasPrefix(r.Msg, outOfUsage)
}

// clearReport drops what the worker last said, and its delivery with it. A line
// already in the orchestrator's prompt still has to leave it: it would hold up
// every other report.
func clearReport(r *agent.Report) {
	r.Status, r.Msg, r.TS, r.Pending, r.PendingAt = "", "", time.Time{}, "", 0
	if r.Typed != "" {
		r.PendingAt = time.Now().UnixNano()
	}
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
