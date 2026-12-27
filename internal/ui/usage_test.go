package ui

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

func limit(provider, window string, left float64, reset time.Duration, at time.Duration) usageRow {
	r, a := float64(time.Now().Add(reset+time.Minute).Unix())+0.5, float64(time.Now().Add(at).Unix())
	return usageRow{Provider: provider, Window: window, Left: &left, Reset: &r, At: &a}
}

func shown(rows ...usageRow) string {
	m := Model{w: 80, usage: usageState{open: true}}
	m.gotUsage(usageMsg{rows: rows})
	return ansi.Strip(m.View())
}

// line is the screen line holding s.
func line(t *testing.T, screen, s string) string {
	t.Helper()
	for _, l := range strings.Split(screen, "\n") {
		if strings.Contains(l, s) {
			return l
		}
	}
	t.Fatalf("no line with %q in:\n%s", s, screen)
	return ""
}

func TestUsageShowsEveryLimit(t *testing.T) {
	off := limit("agy claude+gpt", "5h", 0, 0, 0)
	off.Left, off.Reset, off.Note = nil, nil, "disabled"
	got := shown(
		limit("claude", "5h", 99, 4*time.Hour, -7*time.Minute),
		limit("claude", "week", 100, 48*time.Hour, -23*time.Hour),
		limit("codex", "5h", 34, 3*time.Hour, 0),
		limit("codex", "week", 88, 28*24*time.Hour, -23*time.Hour),
		limit("agy gemini", "week", 70, time.Hour, 0),
		limit("agy gemini", "5h", 94, time.Hour, 0),
		limit("agy claude+gpt", "week", 0, 50*time.Hour, 0),
		off,
	)
	for _, want := range []string{"Claude ", "Codex ", "Gemini ", "Claude+GPT", "(via Gemini)", "99%", "100%", "34%", "88%", "70%", "94%", "0%", "disabled", "(in 4h)", "(in 2d)", "7m old", "23h old", "read just now"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in:\n%s", want, got)
		}
	}
	if strings.Contains(line(t, got, "70%"), "old") {
		t.Error("a live number shows its age:\n" + got)
	}
	if strings.Index(got, "94%") > strings.Index(got, "70%") {
		t.Error("5 hours comes before week:\n" + got)
	}
	for _, l := range strings.Split(got, "\n") {
		if ansi.StringWidth(l) > 80 || strings.HasSuffix(l, "…") && !strings.HasSuffix(l, "reading…") {
			t.Errorf("over 80 columns: %q", l)
		}
	}
}

func TestUsageUnderTwentyStandsOut(t *testing.T) {
	profile := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.ANSI256)
	defer lipgloss.SetColorProfile(profile)
	m := Model{w: 80, usage: usageState{open: true}}
	m.gotUsage(usageMsg{rows: []usageRow{limit("claude", "5h", 19, time.Hour, 0), limit("claude", "week", 20, time.Hour, 0)}})
	red := "38;5;203m" // errStyle
	if raw := m.View(); !strings.Contains(line(t, raw, "19%"), red) || strings.Contains(line(t, raw, "20%"), red) {
		t.Errorf("only the low row is red: %q", raw)
	}
	got := shown(limit("claude", "5h", 19, time.Hour, 0), limit("claude", "week", 20, time.Hour, 0),
		limit("codex", "5h", 0, time.Hour, 0))
	for want, low := range map[string]bool{" 19%": true, " 20%": false, " 0%": true} {
		if strings.Contains(line(t, got, want), "% !") != low {
			t.Errorf("%s low=%v:\n%s", want, low, got)
		}
		if strings.Contains(got, "!resets") {
			t.Error("mark runs into the reset time:\n" + got)
		}
	}
}

func TestUsagePastResetShowsReset(t *testing.T) {
	got := shown(limit("codex", "5h", 7, -time.Hour, -time.Hour))
	l := line(t, got, "5 hours")
	if !strings.Contains(l, "reset  since") || strings.Contains(l, "%") || strings.Contains(l, "resets") {
		t.Fatal(got)
	}
}

func TestUsageUnreadableProviderKeepsOthers(t *testing.T) {
	ok := limit("claude", "5h", 55, time.Hour, 0)
	got := shown(ok,
		usageRow{Provider: "codex", Window: "?", Note: "no data: no recent Codex session"},
		usageRow{Provider: "agy", Window: "?", Note: "agy usage failed"})
	line(t, got, "55%")
	line(t, got, "can't read: no data: no recent Codex session")
	if !strings.Contains(line(t, got, "agy usage failed"), "Gemini") || strings.Contains(got, "Claude+GPT") {
		t.Fatal(got)
	}
	// agy answering nothing, or a provider missing altogether, is said too
	got = shown(ok)
	for _, name := range []string{"Codex", "Gemini"} {
		if !strings.Contains(line(t, got, name), "can't read") {
			t.Fatal(got)
		}
	}
	// a read that fails as a whole keeps the last numbers, with their age
	m := Model{usage: usageState{open: true}}
	m.gotUsage(usageMsg{rows: []usageRow{limit("agy gemini", "week", 42, time.Hour, 0)}})
	m.gotUsage(usageMsg{err: errors.New("exit status 1")})
	got = ansi.Strip(m.View())
	line(t, got, "can't read usage: exit status 1")
	if !strings.Contains(line(t, got, "42%"), "old") {
		t.Fatal(got)
	}
}

func TestUsageReadsOnlyWhileOpenAndNeverBlocks(t *testing.T) {
	release := make(chan struct{})
	reads := 0
	m := New(Config{DataDir: t.TempDir(), ReadUsage: func(ctx context.Context) ([]byte, error) {
		if _, ok := ctx.Deadline(); !ok {
			t.Error("a read with no timeout")
		}
		reads++
		<-release
		return json.Marshal([]usageRow{limit("claude", "5h", 61, time.Hour, 0)})
	}})
	m.w, m.h = 80, 8
	var cmd tea.Cmd
	press := func(k string) {
		var next tea.Model
		msg := tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)}
		if k == "esc" {
			msg = tea.KeyMsg{Type: tea.KeyEsc}
		}
		next, cmd = m.Update(msg)
		m = next.(Model)
	}
	// ticked is how many commands a board tick starts: the scan, the next tick and maybe a read.
	ticked := func() int {
		next, c := m.Update(refreshTickMsg{})
		m = next.(Model)
		return len(c().(tea.BatchMsg))
	}
	if ticked() != 2 {
		t.Fatal("read while never opened")
	}
	press("u")
	if cmd == nil || !strings.Contains(m.View(), "reading…") {
		t.Fatal(m.View())
	}
	done := make(chan tea.Msg)
	go func(c tea.Cmd) { done <- c() }(cmd)
	// the read hangs: keys still work, and nothing starts a second one
	press("r")
	if cmd != nil {
		t.Fatal("second read while one runs")
	}
	press("esc")
	if strings.Contains(m.View(), "USAGE") {
		t.Fatal("esc didn't close")
	}
	press("u")
	if cmd != nil {
		t.Fatal("second read while one runs")
	}
	release <- struct{}{}
	next, _ := m.Update(<-done)
	m = next.(Model)
	if !strings.Contains(m.View(), "61%") || reads != 1 {
		t.Fatal(reads, m.View())
	}
	if ticked() != 2 {
		t.Fatal("read again within a minute")
	}
	m.usage.tried = time.Now().Add(-usageEvery)
	if ticked() != 3 || !m.usage.reading || !strings.Contains(m.View(), "61%") {
		t.Fatal("no refresh after a minute, or the old numbers went:", m.View())
	}
	m.usage.reading = false
	// r reads again, and the new numbers replace the old
	press("r")
	if cmd == nil {
		t.Fatal("r didn't read")
	}
	go func(c tea.Cmd) { done <- c() }(cmd)
	release <- struct{}{}
	next, _ = m.Update(<-done)
	m = next.(Model)
	if strings.Count(m.View(), "61%") != 1 || len(m.usage.rows) != 1 || reads != 2 {
		t.Fatal("refresh:", reads, m.View())
	}
	press("q")
	if cmd == nil || cmd() != (tea.QuitMsg{}) {
		t.Fatal("q didn't quit")
	}
	m.exiting = false
	press("u")
	m.usage.tried = time.Now().Add(-time.Hour)
	if ticked() != 2 {
		t.Fatal("read while closed")
	}
}

func TestUsageTimeIsLocal(t *testing.T) {
	local := time.Local
	time.Local = time.FixedZone("", -3*3600)
	defer func() { time.Local = local }()
	now := time.Date(2030, 1, 6, 12, 0, 0, 0, time.UTC) // a Sunday, 09:00 local
	for in, want := range map[time.Duration]string{
		9 * time.Hour:       "18:00",
		2 * 24 * time.Hour:  "Tue 09:00",
		7 * 24 * time.Hour:  "Sun 13 Jan",
		-2 * 24 * time.Hour: "Fri 09:00",
	} {
		if got := usageTime(now, now.Add(in)); got != want {
			t.Errorf("%v: %q, want %q", in, got, want)
		}
	}
}

func TestUsageScrolls(t *testing.T) {
	m := Model{w: 80, h: 5, usage: usageState{open: true}}
	m.gotUsage(usageMsg{rows: []usageRow{limit("claude", "5h", 55, time.Hour, 0)}})
	for range 30 {
		next, _ := m.usageKey("j")
		m = next.(Model)
	}
	got := ansi.Strip(m.View())
	if len(strings.Split(got, "\n")) > 5 || !strings.Contains(got, "Gemini") {
		t.Fatal(got)
	}
}
