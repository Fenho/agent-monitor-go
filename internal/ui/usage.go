package ui

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/Fenho/agent-monitor-go/internal/agent"
	"github.com/Fenho/agent-monitor-go/internal/setup"
)

const (
	usageEvery   = time.Minute      // how often the open screen reads again
	usageTimeout = 90 * time.Second // over the script's own 60s wait for agy
	usageLow     = 20               // % left under which orchestrators stop launching
)

// usageState is the u screen. The last numbers stay while it is closed.
type usageState struct {
	open    bool
	reading bool
	rows    []usageRow
	read    time.Time // when rows arrived
	tried   time.Time // when the latest read started
	err     error     // the latest read failed as a whole
	offset  int
}

// usageRow is one limit, as skills/dispatch/usage --json prints it.
type usageRow struct {
	Provider string   `json:"provider"`
	Window   string   `json:"window"`
	Left     *float64 `json:"left"`
	Reset    *float64 `json:"reset"` // epoch seconds
	At       *float64 `json:"at"`    // when the number was taken, epoch seconds
	Note     string   `json:"note"`
}

type usageMsg struct {
	rows []usageRow
	err  error
}

// startUsage reads the numbers off the event loop, unless a read is running.
func (m *Model) startUsage() tea.Cmd {
	if m.usage.reading {
		return nil
	}
	m.usage.reading, m.usage.tried = true, time.Now()
	read := m.cfg.ReadUsage
	if read == nil {
		read = setup.UsageJSON
	}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), usageTimeout)
		defer cancel()
		var msg usageMsg
		data, err := read(ctx)
		if err == nil {
			err = json.Unmarshal(data, &msg.rows)
		}
		if ctx.Err() != nil {
			err = fmt.Errorf("timed out after %s", usageTimeout)
		}
		msg.err = err
		return msg
	}
}

func (m *Model) gotUsage(msg usageMsg) {
	m.usage.reading = false
	m.usage.err = msg.err
	if msg.err == nil {
		m.usage.rows, m.usage.read = msg.rows, time.Now()
	}
}

func (m Model) usageKey(k string) (tea.Model, tea.Cmd) {
	switch k {
	case "esc", "u":
		m.usage.open = false
	case "q":
		return m.quitOrWait(tea.Quit)
	case "r":
		return m, m.startUsage()
	case "down", "j":
		m.usage.offset = min(m.usage.offset+1, max(0, len(m.usageLines(time.Now()))-m.usageHeight()))
	case "up", "k":
		m.usage.offset = max(0, m.usage.offset-1)
	}
	return m, nil
}

func (m Model) usageHeight() int {
	if m.h == 0 { // no size yet
		return math.MaxInt32
	}
	return max(1, m.h-3)
}

func (m Model) usageWidth() int { return cmp.Or(m.w, 80) }

func (m Model) usageScreen() string {
	now := time.Now()
	w := m.usageWidth()
	status := ""
	switch {
	case m.usage.reading:
		status = "reading…"
	case !m.usage.read.IsZero():
		status = "read just now"
		if now.Sub(m.usage.read) >= time.Minute {
			status = "read " + short(now.Sub(m.usage.read)) + " ago"
		}
	}
	gap := max(1, min(w, 80)-len("  USAGE")-ansi.StringWidth(status))
	header := titleStyle.Render("  USAGE") + strings.Repeat(" ", gap) + dimStyle.Render(status)

	lines := m.usageLines(now)
	height := m.usageHeight()
	start := max(0, min(m.usage.offset, len(lines)-height))
	lines = lines[start:min(len(lines), start+min(height, len(lines)))]
	out := []string{header, ""}
	out = append(out, lines...)
	footer := footerStyle.Render("  u/Esc back   r read again   j/k scroll   q quit")
	if m.exit != nil {
		footer = "  " + waitingStyle.Render("finishing ship…")
	}
	out = append(out, footer)
	for i := range out {
		out[i] = ansi.Truncate(out[i], w, "…")
	}
	return strings.Join(out, "\n")
}

// usageLines is the body: a group per subscription, a row per limit.
func (m Model) usageLines(now time.Time) []string {
	var lines []string
	if m.usage.err != nil {
		lines = append(lines, "  "+errStyle.Render("can't read usage: "+agent.Line(m.usage.err.Error())), "")
	}
	if m.usage.read.IsZero() {
		if m.usage.err == nil {
			lines = append(lines, dimStyle.Render("  reading…"), "")
		}
		return lines
	}
	bar := max(10, min(20, m.usageWidth()-68))
	for _, g := range []struct{ provider, name, via string }{
		{"claude", "Claude", ""},
		{"codex", "Codex", ""},
		{"agy gemini", "Gemini", ""},
		{"agy claude+gpt", "Claude+GPT", "(via Gemini)"},
	} {
		rows := slices.DeleteFunc(slices.Clone(m.usage.rows), func(r usageRow) bool { return r.Provider != g.provider })
		slices.SortStableFunc(rows, func(a, b usageRow) int { // 5 hours before week
			return cmp.Compare(windowRank(a.Window), windowRank(b.Window))
		})
		if len(rows) == 0 {
			// A failed agy read has one row for both its pools.
			if g.provider == "agy claude+gpt" && !slices.ContainsFunc(m.usage.rows, func(r usageRow) bool { return r.Provider == "agy gemini" }) {
				continue
			}
			why := "no numbers"
			for _, r := range m.usage.rows {
				if r.Provider == "agy" && g.provider == "agy gemini" {
					why = r.Note
				}
			}
			rows = []usageRow{{Window: "?", Note: why}}
		}
		names := []string{g.name}
		if g.via != "" {
			names = append(names, g.via)
		}
		for i := range max(len(rows), len(names)) {
			name, row := "", ""
			if i < len(names) {
				name = names[i]
			}
			if i < len(rows) {
				row = m.usageLimit(rows[i], bar, now)
			}
			lines = append(lines, fmt.Sprintf("  %-13s%s", name, row))
		}
		lines = append(lines, "")
	}
	return lines
}

func windowRank(w string) int {
	if w == "week" {
		return 1
	}
	return 0
}

func (m Model) usageLimit(r usageRow, bar int, now time.Time) string {
	if r.Window == "?" {
		return errStyle.Render("can't read: " + agent.Line(r.Note))
	}
	label := r.Window
	if label == "5h" {
		label = "5 hours"
	}
	label = fmt.Sprintf("%-9s", agent.Line(label))
	old := ""
	if r.At != nil {
		at := time.Unix(int64(*r.At), 0)
		// agy answers live: its age only matters once the screen's copy is old.
		if !strings.HasPrefix(r.Provider, "agy") || m.usage.err != nil || now.Sub(at) >= 2*usageEvery {
			old = "  " + dimStyle.Render(short(now.Sub(at))+" old")
		}
	}
	var reset time.Time
	if r.Reset != nil {
		reset = time.Unix(int64(*r.Reset), 0)
	}
	switch {
	case !reset.IsZero() && !reset.After(now):
		return label + dimStyle.Render(strings.Repeat("·", bar)) + " reset  " + fmt.Sprintf("%-27s", "since "+usageTime(now, reset)) + old
	case r.Left == nil:
		return label + dimStyle.Render(cmp.Or(agent.Line(r.Note), "unknown")) + old
	}
	left := max(0, min(*r.Left, 100))
	full := int(math.Round(left / 100 * float64(bar)))
	if left < 100 {
		full = min(full, bar-1) // only a full limit gets a full bar
	}
	meter := label + strings.Repeat("█", full) + strings.Repeat("░", bar-full) + fmt.Sprintf(" %4.0f%%", left)
	if math.RoundToEven(left) < usageLow { // rounded as printed
		meter = waitingStyle.Foreground(errStyle.GetForeground()).Render(meter+" !") + " "
	} else {
		meter += "   "
	}
	when := ""
	if !reset.IsZero() {
		when = fmt.Sprintf("resets %s (in %s)", usageTime(now, reset), short(reset.Sub(now)))
	}
	return meter + fmt.Sprintf("%-26s", when) + old
}

// short is d in its largest whole unit, so a row fits 80 columns.
func short(d time.Duration) string {
	switch {
	case d >= 24*time.Hour:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	case d >= time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	return fmt.Sprintf("%dm", max(0, int(d.Minutes())))
}

// usageTime is t in local time, with only as much date as tells it apart.
func usageTime(now, t time.Time) string {
	day := func(t time.Time) time.Time {
		y, mo, d := t.Date()
		return time.Date(y, mo, d, 0, 0, 0, 0, time.UTC)
	}
	switch days := int(day(t.Local()).Sub(day(now.Local())).Hours() / 24); {
	case days == 0:
		return t.Local().Format("15:04")
	case days > -7 && days < 7:
		return t.Local().Format("Mon 15:04")
	}
	return t.Local().Format("Mon 2 Jan")
}
