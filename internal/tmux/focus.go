package tmux

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// RememberPane records a visit to a pane (tmux: on the pane itself, so a
// closed pane drops out of the history; Rex: in DATA_DIR/seen).
func RememberPane(paneID string) {
	if isPaneID(paneID) {
		_ = mux.setOpt(paneID, "last-seen", strconv.FormatInt(time.Now().UnixNano(), 10))
	}
}

// isPaneID: a tmux pane id (%N) or a Rex block id.
func isPaneID(id string) bool {
	return strings.HasPrefix(id, "%") && isAllDigits(id[1:]) || strings.HasPrefix(id, "block:")
}

// FocusHistory returns the popup's source pane, followed by visited panes in
// most-recent-first order. The dashboard matches these against its live cards.
func FocusHistory() []string {
	sourcePane := mux.current()
	RememberPane(sourcePane)
	seen, _ := mux.opts("last-seen")

	type visit struct {
		pane string
		at   int64
	}
	var visits []visit
	for _, kv := range seen {
		if at, err := strconv.ParseInt(kv[1], 10, 64); err == nil && kv[0] != sourcePane {
			visits = append(visits, visit{kv[0], at})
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
