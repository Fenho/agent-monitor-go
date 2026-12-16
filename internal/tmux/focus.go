package tmux

import (
	"cmp"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
)

const lastSeenOption = "@agent-monitor-last-seen"

// RememberPane records a visit on the pane itself, so a closed pane drops
// out of the history automatically.
func RememberPane(paneID string) {
	if strings.HasPrefix(paneID, "%") && isAllDigits(paneID[1:]) {
		at := strconv.FormatInt(time.Now().UnixNano(), 10)
		_, _ = tmuxOut("set-option", "-p", "-t", paneID, lastSeenOption, at)
	}
}

// FocusHistory returns the popup's source pane, followed by visited panes in
// most-recent-first order. The dashboard matches these against its live cards.
func FocusHistory() []string {
	sourcePane := os.Getenv("TMUX_PANE")
	if sourcePane == "" {
		sourcePane, _ = tmuxOut("display-message", "-p", "#{pane_id}")
	}
	RememberPane(sourcePane)
	out, _ := tmuxOut("list-panes", "-a", "-F", "#{pane_id} #{"+lastSeenOption+"}")

	type visit struct {
		pane string
		at   int64
	}
	var visits []visit
	for _, line := range strings.Split(out, "\n") {
		pane, stamp, _ := strings.Cut(line, " ")
		if at, err := strconv.ParseInt(stamp, 10, 64); err == nil && pane != sourcePane {
			visits = append(visits, visit{pane, at})
		}
	}
	slices.SortStableFunc(visits, func(a, b visit) int {
		return cmp.Compare(b.at, a.at)
	})
	history := []string{sourcePane}
	for _, v := range visits {
		history = append(history, v.pane)
	}
	return history
}
