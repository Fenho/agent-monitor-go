package tmux

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/Fenho/agent-monitor-go/internal/agent"
)

// A worker whose CLI stops on a usage limit can't report it, so `watch` spots
// the message on its screen and tells the orchestrator.

// usageLimit matches the message a CLI stops on (Claude Code, Codex, agy), not
// its earlier "less than 5% of your limit left" warnings.
var usageLimit = regexp.MustCompile(`(?i)hit your (\S+ )?limit|usage limit reached|quota reached|RESOURCE_EXHAUSTED`)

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
		if usageLimit.MatchString(l) {
			return l
		}
		n++
	}
	return ""
}

const outOfUsage = "out of usage: "

// NotifyOutOfUsage tells each session's orchestrator, once, about a dispatched
// worker showing a usage-limit message. The record's blocked status is what
// remembers it was told; Handoff clears it. The Blocked count is not touched:
// the model didn't get stuck.
// Two scans at once may both send it; rare and harmless.
func NotifyOutOfUsage(dataDir string, projects []agent.Project) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	var errs []error
	for _, p := range projects {
		for _, a := range p.Agents {
			r := a.Report
			if a.OutOfUsage == "" || r == nil || (r.Status == agent.StatusBlocked && strings.HasPrefix(r.Msg, outOfUsage)) {
				continue
			}
			u := *r
			u.Status, u.TS, u.Msg = agent.StatusBlocked, time.Now(), outOfUsage+a.OutOfUsage
			if err := agent.WriteReport(agent.ReportsDir(dataDir), strings.TrimPrefix(a.PaneID, "%"), u); err != nil {
				errs = append(errs, err)
				continue
			}
			// A handed-off record reads "claude→codex": the last one is running.
			cli, model := lastOf(u.CLI), lastOf(u.Model)
			// <cli> <model> stay blank: the orchestrator picks one with quota left.
			line := fmt.Sprintf(`[report] %s blocked: its CLI (%s) is out of usage: %q. Check its pane, then hand it off: %s handoff %s --cli <cli> --model <model>`,
				a.WindowName, strings.TrimSpace(cli+" "+model), a.OutOfUsage, exe, a.WindowName)
			if _, err := tellOrchestrator(dataDir, a.Session, a.PaneID, line); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}

func lastOf(s string) string {
	parts := strings.Split(s, "→")
	return parts[len(parts)-1]
}

// Watch scans every interval and notifies about workers out of usage, until the
// tmux server goes away. Only one runs per data dir: a second returns at once.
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
	for {
		if _, err := tmuxOut("list-sessions"); err != nil {
			return nil
		}
		projects, _, err := Scan(stateDir, dataDir)
		if err == nil {
			err = NotifyOutOfUsage(dataDir, projects)
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "agent-monitor:", err)
		}
		time.Sleep(interval)
	}
}
