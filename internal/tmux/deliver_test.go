package tmux

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/Fenho/agent-monitor-go/internal/agent"
	"github.com/Fenho/agent-monitor-go/internal/state"
)

// fakeMux is a session "proj" whose pane %1 is a Claude orchestrator with a
// prompt that takes keys, and whose other panes are workers.
type fakeMux struct {
	Mux
	mu       sync.Mutex
	name     string
	box      string // what the orchestrator's prompt holds
	screen   string // shown instead of the prompt when set
	foot     string
	draw     func(box, foot string) string // the prompt as its CLI draws it; Claude's when nil
	cmd      string                        // the program in front of %1
	pid      string
	orch     string // "" once closed
	copyMode bool
	gone     bool     // the server
	normal   bool     // vim normal mode
	sent     []string // submitted messages
	keys     []string // everything typed
	onType   func()   // runs after a report was typed: the gap before Enter
	onEnter  func()
	onLook   func()
	looks    int
	slow     int    // looks before what is typed shows
	hidden   string // typed, not on screen yet
	deaf     int    // Enters that do nothing
	enters   int
}

func (m *fakeMux) Name() string { return m.name }
func (m *fakeMux) alive() bool  { return !m.gone }
func (m *fakeMux) listPanes() ([]pane, error) {
	var ps []pane
	for i, id := range []string{m.orch, "%2", "%3"} {
		if id != "" {
			ps = append(ps, pane{id: id, pid: fmt.Sprint(100 + i + 1), session: "proj", sessionKey: "proj", windowIndex: fmt.Sprint(i), windowName: "w" + fmt.Sprint(i)})
		}
	}
	return ps, nil
}
func (m *fakeMux) capture(id string) string {
	if id != m.orch {
		return ""
	}
	var b strings.Builder
	for _, l := range parseStyled(m.captureStyled(id)) {
		b.WriteString(l.String() + "\n")
	}
	return b.String()
}
func (m *fakeMux) captureStyled(string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.screen != "" {
		return m.screen
	}
	if m.draw != nil {
		return m.draw(m.box, m.foot)
	}
	foot := m.foot
	if m.normal {
		foot = claudeNormal
	}
	return claudeScreen(m.box, foot)
}
func (m *fakeMux) front(string) (string, string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.looks++; m.onLook != nil {
		m.onLook()
	}
	if m.hidden != "" {
		if m.slow--; m.slow < 0 {
			m.box, m.hidden = m.box+m.hidden, ""
		}
	}
	return m.pid, m.cmd, nil
}
func (m *fakeMux) sessionOf(string) (string, string, error) { return "proj", "proj", nil }
func (m *fakeMux) locate(id string) (string, string, string, error) {
	return "proj", "proj", "w" + strings.TrimPrefix(id, "%"), nil
}
func (m *fakeMux) sessionPanes(string) ([]string, error) {
	return []string{"%1", "%2", "%3", "%8"}, nil
}
func (m *fakeMux) busy(string) bool { return m.copyMode }
func (m *fakeMux) typeText(id, text string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.keys = append(m.keys, text)
	switch {
	case m.normal && text == "i":
		m.normal = false
		return m.pid, nil
	case text == "\x7f":
		m.box = m.box[:len(m.box)-1]
		return m.pid, nil
	}
	if m.slow > 0 {
		m.hidden += text
		return m.pid, nil
	}
	m.box += text
	if m.onType != nil && strings.HasPrefix(text, "[report]") {
		m.onType()
	}
	return m.pid, nil
}
func (m *fakeMux) enter(id, pid string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.enters++; m.enters <= m.deaf {
		return nil
	}
	m.sent, m.box = append(m.sent, strings.TrimSpace(m.box)), ""
	if m.onEnter != nil {
		m.onEnter()
	}
	return nil
}

type deliverRig struct {
	t           *testing.T
	m           *fakeMux
	f           *fake
	data, state string
	d           deliverer
}

func newDeliverRig(t *testing.T) *deliverRig {
	f := newFake(t)
	f.on("ps", "-axo", "101 1 claude\\n102 1 claude\\n103 1 codex\\n")
	t.Setenv("HOME", t.TempDir())
	r := &deliverRig{t: t, f: f, data: t.TempDir(), state: t.TempDir(),
		m: &fakeMux{name: "tmux", foot: claudeFoot, cmd: "claude", pid: "101", orch: "%1"}}
	Use(r.m)
	oldStart, oldEvery, oldKey, oldShow, oldEnter := startDeliver, deliverEvery, keyDelay, showWait, enterEvery
	startDeliver, deliverEvery, keyDelay, showWait, enterEvery = func(string) {}, time.Millisecond, 0, 50*time.Millisecond, 0
	t.Cleanup(func() {
		Use(tmuxMux{})
		startDeliver, deliverEvery, keyDelay, showWait, enterEvery = oldStart, oldEvery, oldKey, oldShow, oldEnter
	})
	r.role("%1")
	r.d = newDeliverer(r.state, r.data)
	return r
}

func (r *deliverRig) role(orch string) {
	if err := agent.WriteStages(filepath.Join(r.data, "stages"), map[string]agent.Role{orch: agent.Orchestrator}); err != nil {
		r.t.Fatal(err)
	}
}

func (r *deliverRig) report(pane, msg string) {
	r.t.Helper()
	if _, err := Report(r.data, pane, "done", msg); err != nil {
		r.t.Fatal(err)
	}
}

func (r *deliverRig) steps(n int) {
	r.t.Helper()
	for range n {
		if err := r.d.step(); err != nil {
			r.t.Fatal(err)
		}
	}
}

func (r *deliverRig) pending(key string) string {
	r.t.Helper()
	rec := agent.ReadReport(agent.ReportsDir(r.data), key)
	if rec == nil {
		r.t.Fatalf("no record %s", key)
	}
	return rec.Pending
}

func (r *deliverRig) hook(s state.State, ago time.Duration) {
	if err := state.Write(r.state, "1", s, time.Now().Add(-ago)); err != nil {
		r.t.Fatal(err)
	}
}

func (r *deliverRig) wantSent(want ...string) {
	r.t.Helper()
	if !slices.Equal(r.m.sent, want) {
		r.t.Errorf("sent %q, want %q", r.m.sent, want)
	}
}

func (r *deliverRig) wantHeld(what string) {
	r.t.Helper()
	if len(r.m.keys) != 0 || len(r.m.sent) != 0 || r.pending("2") != agent.PendingWaiting {
		r.t.Errorf("%s: typed %q, sent %q, pending %q; want it held", what, r.m.keys, r.m.sent, r.pending("2"))
	}
}

func TestDraftHoldsReportUntilSent(t *testing.T) {
	r := newDeliverRig(t)
	r.m.box = "half a draft"
	r.report("%2", "it works")
	r.steps(5)
	r.wantHeld("draft in the prompt")
	if r.m.box != "half a draft" {
		t.Errorf("draft = %q", r.m.box)
	}
	r.m.box = "" // sent
	r.steps(5)
	r.wantSent("[report] w2 done: it works")
	if r.pending("2") != "" {
		t.Errorf("pending = %q", r.pending("2"))
	}
}

// newCodexRig's orchestrator is Codex 0.180, with its shaded box.
func newCodexRig(t *testing.T) *deliverRig {
	r := newDeliverRig(t)
	r.f.on("ps", "-axo", "101 1 codex\\n102 1 claude\\n103 1 codex\\n")
	r.m.cmd, r.m.foot = "codex", shadedFoot
	r.m.draw = func(box, foot string) string {
		if box == "" {
			box = codexHint
		}
		return shadedScreen(box, foot)
	}
	return r
}

func TestCodexShadedBoxGetsReport(t *testing.T) {
	r := newCodexRig(t)
	r.report("%2", "it works")
	r.steps(5)
	r.wantSent("[report] w2 done: it works")
	if r.pending("2") != "" {
		t.Errorf("pending = %q", r.pending("2"))
	}
}

func TestCodexUsageNoticeOverBox(t *testing.T) {
	r := newCodexRig(t)
	draw := r.m.draw
	r.m.draw = func(box, foot string) string {
		return strings.Replace(draw(box, foot), "done.\n\n", "done.\n\n  Local  ⌃x b cycle\n"+lowUsage, 1)
	}
	r.m.box = "half a draft"
	r.report("%2", "it works")
	r.steps(5)
	r.wantHeld("draft under the usage notice")
	if r.m.box != "half a draft" {
		t.Errorf("draft = %q", r.m.box)
	}
	r.m.box = "" // sent
	r.steps(5)
	r.wantSent("[report] w2 done: it works")
	if r.pending("2") != "" {
		t.Errorf("pending = %q", r.pending("2"))
	}
}

func TestCodexPanelBesideChat(t *testing.T) {
	r := newCodexRig(t)
	draw, hint := r.m.draw, panelIdle
	r.m.draw = func(box, foot string) string { return withPanel(draw(box, foot), hint) }
	r.m.box = "half a draft"
	r.report("%2", "it works")
	r.steps(5)
	r.wantHeld("draft beside the panel")
	if r.m.box != "half a draft" {
		t.Errorf("draft = %q", r.m.box)
	}
	r.m.box, hint = "", panelFocused
	r.steps(5)
	r.wantHeld("panel focused")
	hint = panelIdle
	r.steps(5)
	r.wantSent("[report] w2 done: it works")
	if r.pending("2") != "" {
		t.Errorf("pending = %q", r.pending("2"))
	}
	// The user goes to the panel between typing and Enter.
	r.m.sent = nil
	r.report("%2", "again")
	r.m.onType = func() { hint = panelFocused }
	r.steps(5)
	r.wantSent()
	if r.pending("2") != agent.PendingUnsent {
		t.Errorf("focus moved: pending = %q, want unsent", r.pending("2"))
	}
}

// The file beside the chat can hold the words Codex shows while it works or asks.
func TestCodexPanelTextIsNotItsState(t *testing.T) {
	for _, words := range []string{"esc to interrupt", "Would you like to run the following command?"} {
		r := newCodexRig(t)
		draw := r.m.draw
		r.m.draw = func(box, foot string) string {
			return strings.ReplaceAll(withPanel(draw(box, foot), panelIdle), "row of the file", words)
		}
		r.report("%2", "it works")
		r.steps(5)
		r.wantSent("[report] w2 done: it works")
	}
	for name, chat := range map[string]string{"working": "• Working (12s • esc to interrupt)\n\n" + shadedBox(codexHint, shadedFoot), "question": shadedQuestion} {
		r := newCodexRig(t)
		r.m.screen = withPanel(chat, panelIdle)
		r.report("%2", "it works")
		r.steps(5)
		r.wantHeld(name + " beside the panel")
	}
}

func TestCodexShadedDraftHoldsReport(t *testing.T) {
	r := newCodexRig(t)
	r.m.box = "half a draft"
	r.report("%2", "it works")
	r.steps(5)
	r.wantHeld("draft in the shaded box")
	if r.m.box != "half a draft" {
		t.Errorf("draft = %q", r.m.box)
	}
	r.m.box = "" // sent
	r.steps(5)
	r.wantSent("[report] w2 done: it works")
}

func TestCodexShadedMenuOrQuestionNotTyped(t *testing.T) {
	const text = "[report] w2 done: it works"
	menu := "• All done.\n\n" + shadedSlashMenu
	for name, screen := range map[string]string{
		"question":       shadedQuestion,
		"picker":         shadedPicker,
		"slash menu":     menu + shadedBox("/", shadedFoot),
		"help":           menu + shadedBox(codexHint, shadedFoot),
		"history search": shadedScreen(codexHint, "  Model low · ~/work\n  reverse-i-search: \n"),
	} {
		r := newCodexRig(t)
		r.m.screen = screen
		r.hook(state.Done, 5*time.Minute)
		r.report("%2", "it works")
		r.steps(5)
		r.wantHeld(name)
	}
	// They open between typing and Enter.
	for name, screen := range map[string]string{"question": shadedQuestion, "menu": menu + shadedBox(text, shadedFoot)} {
		r := newCodexRig(t)
		r.report("%2", "it works")
		r.m.onType = func() { r.m.screen = screen }
		r.steps(5)
		r.wantSent()
		if r.pending("2") != agent.PendingUnsent {
			t.Errorf("%s in the gap: pending = %q, want unsent", name, r.pending("2"))
		}
	}
}

func TestTwoReportsInOrderOnceEach(t *testing.T) {
	r := newDeliverRig(t)
	r.report("%3", "first")
	r.report("%2", "second")
	r.m.onEnter = func() { // the report starts a turn
		if r.pending("2") != agent.PendingWaiting {
			t.Error("the second report was taken before the first was in")
		}
		r.m.onEnter = nil
	}
	if err := Deliver(r.state, r.data); err != nil {
		t.Fatal(err)
	}
	r.wantSent("[report] w3 done: first", "[report] w2 done: second")
}

func TestOnlyTheLatestReportOfAWorker(t *testing.T) {
	r := newDeliverRig(t)
	r.report("%2", "first try")
	r.report("%2", "second try")
	r.steps(8)
	r.wantSent("[report] w2 done: second try")
}

func TestPermissionQuestionIsNeverAnswered(t *testing.T) {
	// On screen before anything is typed, whatever the hooks last said.
	for _, st := range []state.State{state.Unknown, state.Idle, state.Done, state.Thinking, state.Waiting} {
		r := newDeliverRig(t)
		r.m.screen = claudeQuestion
		if st != state.Unknown {
			r.hook(st, 5*time.Minute)
		}
		r.report("%2", "it works")
		r.steps(5)
		r.wantHeld("question on screen, hooks say " + st.Name())
	}
	// It appears between typing and Enter.
	r := newDeliverRig(t)
	r.report("%2", "it works")
	r.m.onType = func() { r.m.screen = claudeQuestion }
	r.steps(5)
	r.wantSent()
	if r.pending("2") != agent.PendingUnsent {
		t.Errorf("pending = %q, want unsent", r.pending("2"))
	}
	// The hooks know first; the prompt still shows.
	r = newDeliverRig(t)
	r.report("%2", "it works")
	r.m.onType = func() { r.hook(state.Waiting, 0) }
	r.steps(5)
	r.wantSent()
}

func TestReportWaitsForTheTurnToEnd(t *testing.T) {
	r := newDeliverRig(t)
	r.report("%2", "it works")
	r.hook(state.Thinking, 0) // the prompt is empty all along
	r.steps(5)
	r.wantHeld("working")
	r.hook(state.Waiting, 0)
	r.steps(5)
	r.wantHeld("waiting")
	r.hook(state.Done, 0)
	r.steps(5)
	r.wantSent("[report] w2 done: it works")
}

func TestWorkingScreenHoldsWithoutHooks(t *testing.T) {
	r := newDeliverRig(t)
	r.m.screen = "✢ Baking… (12s · ↓ 1k tokens)\n" + claudeScreen("", claudeFoot)
	r.report("%2", "it works")
	r.steps(5)
	r.wantHeld("spinner on screen")
}

// Hooks miss an interrupted turn, and a question dismissed with Esc.
func TestInterruptedTurnStillDelivers(t *testing.T) {
	for _, st := range []state.State{state.Thinking, state.Waiting} {
		r := newDeliverRig(t)
		r.report("%2", "it works")
		r.hook(st, 10*time.Second)
		r.steps(5)
		r.wantHeld("hooks say " + st.Name() + ", 10s old")
		r.hook(st, 2*time.Minute)
		r.steps(5)
		r.wantSent("[report] w2 done: it works")
	}
}

// Just after the user presses Enter the prompt is empty and the hooks are late.
func TestOneFreeLookIsNotEnough(t *testing.T) {
	r := newDeliverRig(t)
	r.report("%2", "it works")
	r.steps(1)
	r.wantHeld("first look")
	r.hook(state.Thinking, 0)
	r.steps(3)
	r.wantHeld("turn started")
}

func TestTypedInTheGapNoEnter(t *testing.T) {
	r := newDeliverRig(t)
	r.report("%2", "it works")
	r.m.onType = func() { r.m.box += "and my own words" }
	r.steps(5)
	r.wantSent()
	if want := "[report] w2 done: it worksand my own words"; r.m.box != want { // nothing erased
		t.Errorf("box = %q", r.m.box)
	}
	projects, _, _, err := Scan(r.state, r.data)
	if err != nil || len(projects) != 1 || projects[0].ReportsUnsent != 1 || projects[0].ReportsWaiting != 0 {
		t.Errorf("projects = %+v, %v; want one unsent report", projects, err)
	}
}

func TestLongLineAndPasteChipGetEnter(t *testing.T) {
	r := newDeliverRig(t)
	long := strings.Repeat("a long report ", 40)
	r.report("%2", long)
	r.m.onType = func() { // wrapped at 60 columns, indented by 2
		b := []rune(r.m.box)
		for i := 58; i < len(b); i += 61 {
			b = slices.Insert(b, i, '\n', ' ', ' ')
		}
		r.m.box = string(b)
	}
	r.steps(5)
	if len(r.m.sent) != 1 || r.pending("2") != "" {
		t.Errorf("wrapped: sent %q, pending %q", r.m.sent, r.pending("2"))
	}
	r = newDeliverRig(t)
	r.report("%2", long)
	r.m.onType = func() { r.m.box = "[Pasted text #3 +1 lines]" }
	r.steps(5)
	r.wantSent("[Pasted text #3 +1 lines]")
}

func TestHoldsOnlyTheReport(t *testing.T) {
	const text = "[report] w done: one two three four"
	long := "[report] w done: " + strings.Repeat("0123456789 ", 190) + "the end"
	if b, _ := findBox(agent.KindClaude, parseStyled(claudeScreen("[Pasted text #1][Pasted text #2] 0123456789 the\n  end", claudeFoot))); !b.holdsOnly(long) {
		t.Error("two chips and a tail: not recognised")
	}
	for box, want := range map[string]bool{
		text:                               true,
		"[Pasted text #1 +40 lines]":       true,
		"[Pasted Content 1390 chars]":      true,
		"[Pasted text #1] four and mine":   false,
		text + "[Pasted text #1]":          false, // the user's own paste
		text + " mine":                     false,
		"mine [Pasted text #1]":            false,
		"[report] w done: one":             false,
		"[Image #1]":                       false,
		"[Pasted text #1][Pasted text #2]": false, // too many for its length
		"":                                 false,
	} {
		b, ok := findBox(agent.KindClaude, parseStyled(claudeScreen(box, claudeFoot)))
		if got := b.holdsOnly(text); !ok || got != want {
			t.Errorf("%q: holdsOnly = %v, want %v", box, got, want)
		}
	}
}

func TestManyReportsAtOnceNeverInterleave(t *testing.T) {
	r := newDeliverRig(t)
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Add(2)
		go func() {
			defer wg.Done()
			_, _ = Report(r.data, "%"+fmt.Sprint(20+i), "done", "ok")
		}()
		go func() { defer wg.Done(); _ = Deliver(r.state, r.data) }()
	}
	wg.Wait()
	if err := Deliver(r.state, r.data); err != nil {
		t.Fatal(err)
	}
	got := slices.Sorted(slices.Values(r.m.sent))
	var want []string
	for i := range 20 {
		want = append(want, fmt.Sprintf("[report] w%d done: ok", 20+i))
	}
	if !slices.Equal(got, want) {
		t.Errorf("sent %q", got)
	}
}

func TestOrchestratorReplacedMeanwhile(t *testing.T) {
	r := newDeliverRig(t)
	r.m.box = "draft"
	r.report("%2", "it works")
	r.steps(3)
	r.role("%8") // the old pane still has its draft
	r.m.orch, r.m.box = "%8", ""
	r.steps(5)
	r.wantSent("[report] w2 done: it works")
	// The reporting worker itself became the orchestrator: never typed into its own pane.
	r = newDeliverRig(t)
	r.report("%2", "it works")
	r.role("%2")
	r.steps(3)
	if len(r.m.keys) != 0 || r.pending("2") != "" {
		t.Errorf("typed %q, pending %q", r.m.keys, r.pending("2"))
	}
}

func TestNoAgentOrCopyModeNotTyped(t *testing.T) {
	r := newDeliverRig(t)
	r.m.copyMode = true
	r.report("%2", "it works")
	r.steps(5)
	r.wantHeld("copy mode")
	r.m.copyMode = false
	r.m.cmd = "nvim /tmp/prompt.md" // the user's editor, opened from the prompt
	r.steps(5)
	r.wantHeld("editor in front")
	r.m.cmd = "-zsh"
	r.steps(5)
	if len(r.m.keys) != 0 || r.pending("2") != "" {
		t.Errorf("shell: typed %q, pending %q; want untyped and cleared", r.m.keys, r.pending("2"))
	}
	if rec := agent.ReadReport(agent.ReportsDir(r.data), "2"); rec.Status != "done" || rec.Msg != "it works" {
		t.Errorf("the dashboard lost the report: %+v", rec)
	}
	// The agent quits between typing and Enter.
	r = newDeliverRig(t)
	r.report("%2", "it works")
	r.m.onType = func() { r.m.cmd, r.m.pid = "-zsh", "99" }
	r.steps(5)
	r.wantSent()
}

func TestRecoveredWorkerSendsNoStaleLine(t *testing.T) {
	r := newDeliverRig(t)
	r.m.box = "draft"
	if err := agent.WriteReport(agent.ReportsDir(r.data), "2", agent.Report{Session: "proj", Window: "w2", CLI: "claude"}); err != nil {
		t.Fatal(err)
	}
	out := []agent.Project{{Session: "proj", Agents: []agent.Agent{{PaneID: "%2", Session: "proj", WindowName: "w2",
		Report: &agent.Report{}, OutOfUsage: "You've hit your usage limit."}}}}
	if err := NotifyOutOfUsage(r.data, out); err != nil {
		t.Fatal(err)
	}
	if r.pending("2") != agent.PendingWaiting {
		t.Fatalf("pending = %q", r.pending("2"))
	}
	r.m.box = ""
	// It ran again, and finished, between two watch passes: no limit on its screen now.
	r.steps(5)
	if rec := agent.ReadReport(agent.ReportsDir(r.data), "2"); len(r.m.keys) != 0 || rec.Status != "" || rec.Pending != "" {
		t.Errorf("typed %q, record %+v", r.m.keys, rec)
	}
}

const itWorks = "[report] w2 done: it works"

// wantOnce: the report was typed once, sent once, and nothing is left to do.
func (r *deliverRig) wantOnce(what string) {
	r.t.Helper()
	if !slices.Equal(r.m.keys, []string{itWorks}) || !slices.Equal(r.m.sent, []string{itWorks}) || r.pending("2") != "" {
		r.t.Errorf("%s: typed %q, sent %q, pending %q; want it typed and sent once", what, r.m.keys, r.m.sent, r.pending("2"))
	}
	if undelivered(r.data) {
		r.t.Errorf("%s: still looked for", what)
	}
}

// eachCLI runs f with a Claude, a Codex and an agy orchestrator, on tmux and Rex.
func eachCLI(t *testing.T, f func(t *testing.T, r *deliverRig)) {
	for _, backend := range []string{"tmux", "rex"} {
		for _, cli := range []string{"claude", "codex", "agy"} {
			t.Run(backend+"/"+cli, func(t *testing.T) {
				r := newDeliverRig(t)
				if cli == "codex" {
					r = newCodexRig(t)
				} else if cli == "agy" {
					r.f.on("ps", "-axo", "101 1 agy\\n102 1 claude\\n103 1 codex\\n")
					r.m.cmd, r.m.draw = "agy", func(box, _ string) string { return ohAgyScreen(box) }
				}
				r.m.name = backend
				showWait = time.Minute
				f(t, r)
			})
		}
	}
}

func TestSlowPromptGetsReportOnce(t *testing.T) {
	eachCLI(t, func(t *testing.T, r *deliverRig) {
		r.m.slow = 12
		r.report("%2", "it works")
		r.report("%3", "another") // not typed on top of the first, which doesn't show
		r.steps(6)
		if len(r.m.keys) != 1 || r.m.enters != 0 {
			t.Fatalf("before it shows: typed %q, %d Enters", r.m.keys, r.m.enters)
		}
		_ = agent.RemoveReport(agent.ReportsDir(r.data), "3")
		r.steps(20)
		r.wantOnce("slow prompt")
	})
}

func TestIgnoredEnterIsPressedAgain(t *testing.T) {
	eachCLI(t, func(t *testing.T, r *deliverRig) {
		r.m.deaf = 1
		r.report("%2", "it works")
		r.steps(2)
		if r.m.enters != 1 || r.pending("2") != agent.PendingTyping {
			t.Fatalf("after an ignored Enter: %d Enters, pending %q; want the mark kept", r.m.enters, r.pending("2"))
		}
		r.steps(8)
		r.wantOnce("second Enter")
		if r.m.enters != 2 {
			t.Errorf("%d Enters, want 2", r.m.enters)
		}
	})
}

func TestEnterPressedAtMostFourTimes(t *testing.T) {
	r := newDeliverRig(t)
	showWait, r.m.deaf = time.Minute, 1000
	r.report("%2", "it works")
	r.steps(20)
	if r.m.enters != maxEnters || len(r.m.keys) != 1 || r.m.box != itWorks {
		t.Errorf("%d Enters, typed %q, box %q", r.m.enters, r.m.keys, r.m.box)
	}
	// And not in a row.
	r = newDeliverRig(t)
	showWait, enterEvery, r.m.deaf = time.Minute, time.Minute, 1000
	r.report("%2", "it works")
	r.steps(20)
	if r.m.enters != 1 {
		t.Errorf("%d Enters without a pause, want 1", r.m.enters)
	}
}

func TestReportThatNeverShowsIsUnsent(t *testing.T) {
	r := newDeliverRig(t)
	r.m.slow = 1 << 30
	r.report("%2", "it works")
	for range 3 { // and every later pass of watch leaves it at that
		if err := Deliver(r.state, r.data); err != nil {
			t.Fatal(err)
		}
	}
	if r.pending("2") != agent.PendingUnsent || len(r.m.keys) != 1 || r.m.enters != 0 {
		t.Errorf("pending %q, typed %q, %d Enters; want unsent, typed once", r.pending("2"), r.m.keys, r.m.enters)
	}
}

func TestUnsentReportStillInPromptIsSentLater(t *testing.T) {
	eachCLI(t, func(t *testing.T, r *deliverRig) {
		showWait, r.m.slow = 50*time.Millisecond, 1<<30
		r.report("%2", "it works")
		if err := Deliver(r.state, r.data); err != nil || r.pending("2") != agent.PendingUnsent {
			t.Fatalf("pending = %q, %v; want unsent", r.pending("2"), err)
		}
		r.m.slow = 0 // it shows long after Deliver gave up
		if !undelivered(r.data) {
			t.Fatal("watch wouldn't start another Deliver")
		}
		if err := Deliver(r.state, r.data); err != nil {
			t.Fatal(err)
		}
		r.wantOnce("next pass")
	})
	// One left by a version that didn't note what it typed.
	r := newDeliverRig(t)
	r.report("%2", "it works")
	_ = agent.UpdateReport(agent.ReportsDir(r.data), "2", func(rec *agent.Report) *agent.Report {
		rec.Pending = agent.PendingUnsent
		return rec
	})
	r.m.box = itWorks
	if err := Deliver(r.state, r.data); err != nil {
		t.Fatal(err)
	}
	r.wantSent(itWorks)
	if len(r.m.keys) != 0 || r.pending("2") != "" {
		t.Errorf("old record: typed %q, pending %q", r.m.keys, r.pending("2"))
	}
}

func TestUserTextWithReportIsNeverSentOrErased(t *testing.T) {
	pass := func(r *deliverRig) {
		t.Helper()
		if err := Deliver(r.state, r.data); err != nil {
			t.Fatal(err)
		}
	}
	for name, box := range map[string]string{
		"a word after":      itWorks + " thanks",
		"a word before":     "wait " + itWorks,
		"a letter removed":  itWorks[:len(itWorks)-1],
		"their own message": "deploy it",
		"their own paste":   "[Pasted text #4 +12 lines]",
	} {
		// During the wait for the report to show.
		r := newDeliverRig(t)
		r.m.slow = 4
		r.report("%2", "it works")
		r.m.onLook = func() {
			if len(r.m.keys) == 1 && r.m.slow <= 1 {
				r.m.box, r.m.hidden, r.m.slow, r.m.onLook = box, "", 0, nil
			}
		}
		pass(r)
		pass(r)
		if r.m.enters != 0 || r.m.box != box || len(r.m.keys) != 1 || r.pending("2") != agent.PendingUnsent {
			t.Errorf("%s, in the wait: %d Enters, box %q, typed %q, pending %q", name, r.m.enters, r.m.box, r.m.keys, r.pending("2"))
		}
		// After an Enter that did nothing.
		r = newDeliverRig(t)
		r.m.deaf = 1000
		r.report("%2", "it works")
		r.steps(2)
		n := r.m.enters
		r.m.box = box
		pass(r)
		pass(r)
		if n == 0 || r.m.enters != n || r.m.box != box || len(r.m.keys) != 1 || r.pending("2") != agent.PendingUnsent {
			t.Errorf("%s, after Enter: %d Enters then %d, box %q, typed %q, pending %q", name, n, r.m.enters, r.m.box, r.m.keys, r.pending("2"))
		}
		// Hours later, in the prompt of an unsent report.
		r = newDeliverRig(t)
		r.m.slow = 1 << 30
		r.report("%2", "it works")
		pass(r)
		r.m.box, r.m.hidden = box, ""
		pass(r)
		if r.m.enters != 0 || r.m.box != box || r.pending("2") != agent.PendingUnsent {
			t.Errorf("%s, later: %d Enters, box %q, pending %q", name, r.m.enters, r.m.box, r.pending("2"))
		}
		// The word is taken out again: only the report is left.
		if name == "a word after" {
			r.m.box = itWorks
			pass(r)
			r.wantOnce("word taken out")
		}
	}
}

// A chip doesn't say whose text it stands for.
func TestUserPasteIsNotTakenForALongReport(t *testing.T) {
	long := strings.TrimSpace(strings.Repeat("a long report ", 100))
	line := "[report] w2 done: " + long
	own := fmt.Sprintf("[Pasted Content %d chars]", len(line))
	eachCLI(t, func(t *testing.T, r *deliverRig) {
		for _, box := range []string{"[Pasted text #2 +80 lines]", "[Pasted Content 5000 chars]", own + "[Pasted Content 5000 chars]"} {
			r.m.box, r.m.hidden, r.m.keys, r.m.slow = "", "", nil, 1<<30
			r.report("%2", long)
			r.steps(3)
			if len(r.m.keys) != 1 {
				t.Fatalf("typed %d times", len(r.m.keys))
			}
			r.m.box, r.m.hidden = box, "" // instead of the report, or with it
			r.steps(5)
			if r.m.enters != 0 || r.m.box != box || r.pending("2") != agent.PendingUnsent {
				t.Fatalf("%d Enters, box %q, pending %q", r.m.enters, r.m.box, r.pending("2"))
			}
			_ = agent.RemoveReport(agent.ReportsDir(r.data), "2")
			clear(r.d.tries)
		}
	})
	// Codex's own chip for it, shown late, has its length.
	r := newCodexRig(t)
	showWait, r.m.slow = time.Minute, 1<<30
	r.report("%2", long)
	r.steps(3)
	r.m.box, r.m.hidden = own, ""
	r.steps(3)
	r.wantSent(own)
}

// Saving the record waits for the reports lock; the prompt can change meanwhile.
func TestPromptChangedWhileRecordIsSavedNoEnter(t *testing.T) {
	changes := map[string]func(*fakeMux){
		"a word added":    func(m *fakeMux) { m.box += " thanks" },
		"erased":          func(m *fakeMux) { m.box = "" },
		"a question":      func(m *fakeMux) { m.screen = claudeQuestion },
		"another process": func(m *fakeMux) { m.pid = "201" },
	}
	for name, change := range changes {
		for _, repeated := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/repeated=%v", name, repeated), func(t *testing.T) {
				r := newDeliverRig(t)
				showWait = time.Minute
				wantEntered, wantEnters := "", 0
				if repeated {
					r.m.deaf, wantEntered, wantEnters = 1, "101", 1
				} else {
					r.m.slow = 1 << 30
				}
				r.report("%2", "it works")
				r.steps(2)
				if !repeated { // typed, and it shows only now
					r.m.box, r.m.hidden = itWorks, ""
				}
				if r.m.box != itWorks || r.m.enters != wantEnters {
					t.Fatalf("box %q, %d Enters before the press", r.m.box, r.m.enters)
				}
				v := r.d.look("%1", "")

				lock, err := os.OpenFile(agent.ReportsDir(r.data)+".lock", os.O_CREATE|os.O_RDWR, 0o644)
				if err != nil {
					t.Fatal(err)
				}
				defer lock.Close()
				if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
					t.Fatal(err)
				}
				done := make(chan error, 1)
				go func() { done <- r.d.press("2", "%1", itWorks, v) }()
				select {
				case <-done:
					t.Fatal("pressed without saving first")
				case <-time.After(20 * time.Millisecond):
				}
				r.m.mu.Lock()
				change(r.m)
				box := r.m.box
				r.m.mu.Unlock()
				lock.Close()
				if err := <-done; err != nil {
					t.Fatal(err)
				}
				rec := agent.ReadReport(agent.ReportsDir(r.data), "2")
				if r.m.enters != wantEnters || r.m.box != box || rec.Entered != wantEntered || rec.Pending != agent.PendingTyping {
					t.Fatalf("%d Enters, box %q, record %+v; want no Enter and entered=%q", r.m.enters, r.m.box, rec, wantEntered)
				}
				if !repeated { // an empty prompt isn't taken for a submitted report
					r.m.box, r.m.screen = "", ""
					r.steps(2)
					if r.pending("2") == "" || r.m.enters != 0 {
						t.Errorf("pending %q, %d Enters after the prompt was emptied", r.pending("2"), r.m.enters)
					}
				}
			})
		}
	}
}

// Enter did nothing, then a question hides the prompt with the report in it.
func TestQuestionOverPromptKeepsTheMark(t *testing.T) {
	r := newDeliverRig(t)
	showWait, r.m.deaf = time.Minute, 1
	r.report("%2", "it works")
	r.m.onLook = func() {
		if r.m.enters == 1 {
			r.m.screen = claudeQuestion
		}
	}
	r.steps(6)
	if r.pending("2") == "" || r.m.enters != 1 {
		t.Fatalf("pending %q, %d Enters; want the mark kept", r.pending("2"), r.m.enters)
	}
	r.m.onLook, r.m.screen = nil, ""
	r.steps(3)
	r.wantOnce("question answered")
}

// The worker runs again, so its record is cleared, with its line in the prompt.
func TestClearedReportLeavesThePrompt(t *testing.T) {
	r := newDeliverRig(t)
	r.m.deaf = 1
	r.report("%2", "it works")
	r.steps(2)
	_ = agent.UpdateReport(agent.ReportsDir(r.data), "2", func(rec *agent.Report) *agent.Report {
		clearReport(rec)
		return rec
	})
	r.report("%3", "another")
	if err := Deliver(r.state, r.data); err != nil {
		t.Fatal(err)
	}
	r.wantSent(itWorks, "[report] w3 done: another")
	if undelivered(r.data) {
		t.Error("still looked for")
	}
}

// Enter worked, but a slow CLI still shows the old screen; or its sender died.
func TestSubmittedReportNeverArrivesTwice(t *testing.T) {
	eachCLI(t, func(t *testing.T, r *deliverRig) {
		showWait = 50 * time.Millisecond
		r.report("%2", "it works")
		var frozen string
		r.m.onType = func() {
			box := r.m.box
			if r.m.draw != nil {
				frozen = r.m.draw(box, r.m.foot)
			} else {
				frozen = claudeScreen(box, r.m.foot)
			}
		}
		r.m.onEnter = func() { // what an Enter on an empty prompt does: nothing
			r.m.screen = frozen
			r.m.sent = slices.DeleteFunc(r.m.sent, func(s string) bool { return s == "" })
		}
		if err := Deliver(r.state, r.data); err != nil {
			t.Fatal(err)
		}
		r.m.screen = ""
		for range 3 {
			if err := Deliver(r.state, r.data); err != nil {
				t.Fatal(err)
			}
		}
		r.wantOnce("frozen after Enter")
		// The user brings it back from the prompt's history: that is theirs.
		r.m.box = itWorks
		if err := Deliver(r.state, r.data); err != nil {
			t.Fatal(err)
		}
		r.wantOnce("recalled")
	})
	// Or a turn starts at once.
	r := newDeliverRig(t)
	showWait = time.Minute
	r.report("%2", "it works")
	r.m.onEnter = func() { r.hook(state.Thinking, 0) }
	r.steps(12)
	r.wantOnce("turn started")
}

func TestCrashBetweenTypingAndEnterRecovers(t *testing.T) {
	for _, entered := range []bool{false, true} {
		r := newDeliverRig(t)
		r.report("%2", "it works")
		r.steps(1)
		died := make(chan struct{})
		if entered {
			r.m.onEnter = func() { r.m.mu.Unlock(); close(died); select {} }
		} else {
			r.m.onType = func() { r.m.mu.Unlock(); close(died); select {} }
		}
		go func() { _ = r.d.step() }() // never returns: its process is gone
		<-died
		r.m.mu.Lock() // what the dead sender's defer would have let go
		r.m.onType, r.m.onEnter = nil, nil
		if r.pending("2") != agent.PendingTyping {
			t.Fatalf("pending = %q, want typing", r.pending("2"))
		}
		r.m.mu.Unlock()
		if err := Deliver(r.state, r.data); err != nil {
			t.Fatal(err)
		}
		r.wantOnce(fmt.Sprintf("crash, Enter pressed: %v", entered))
	}
}

// A newer report of the same worker doesn't leave the older one in the prompt.
func TestReplacedReportLeavesThePrompt(t *testing.T) {
	r := newDeliverRig(t)
	r.m.deaf = 1
	r.report("%2", "it works")
	r.steps(2)
	r.report("%2", "it works better")
	if err := Deliver(r.state, r.data); err != nil {
		t.Fatal(err)
	}
	r.wantSent(itWorks, itWorks+" better")
	if r.pending("2") != "" || undelivered(r.data) {
		t.Errorf("pending = %q", r.pending("2"))
	}
}

func TestMoveGoesAheadWhileReportIsAwaited(t *testing.T) {
	r := newDeliverRig(t)
	showWait, r.m.slow = time.Minute, 1<<30
	r.report("%2", "it works")
	r.steps(3)
	unlock, err := lockMove(r.data) // refuses at once when it is taken
	if err != nil {
		t.Fatalf("move blocked by a report that doesn't show: %v", err)
	}
	n := r.m.looks
	r.steps(3)
	if r.m.looks != n {
		t.Error("looked at the orchestrator during the move")
	}
	r.m.mu.Lock()
	r.m.pid, r.m.hidden = "201", "" // handed off: another process in front
	r.m.mu.Unlock()
	unlock()
	r.steps(3)
	if r.pending("2") != agent.PendingUnsent || len(r.m.keys) != 1 || r.m.enters != 0 {
		t.Errorf("pending %q, typed %q, %d Enters", r.pending("2"), r.m.keys, r.m.enters)
	}
}

func TestUnsentReportIsLookedForOnlyForADay(t *testing.T) {
	r := newDeliverRig(t)
	r.m.slow = 1 << 30
	r.report("%2", "it works")
	if err := Deliver(r.state, r.data); err != nil {
		t.Fatal(err)
	}
	n := r.m.looks
	r.steps(20) // a new look at once, then one a minute
	if got := r.m.looks - n; got != 1 && got != 0 {
		t.Errorf("%d looks in a row for an unsent report", got)
	}
	_ = agent.UpdateReport(agent.ReportsDir(r.data), "2", func(rec *agent.Report) *agent.Report {
		rec.PendingAt = time.Now().Add(-25 * time.Hour).UnixNano()
		return rec
	})
	if undelivered(r.data) {
		t.Error("still looked for after a day")
	}
}

func TestCrashNeverTypesTwice(t *testing.T) {
	// A sender that died before or after Enter leaves the same mark.
	r := newDeliverRig(t)
	r.report("%2", "it works")
	if err := r.d.mark("2", agent.PendingWaiting, agent.PendingTyping); err != nil {
		t.Fatal(err)
	}
	r.report("%3", "another")
	if err := Deliver(r.state, r.data); err != nil {
		t.Fatal(err)
	}
	r.wantSent("[report] w3 done: another")
	if r.pending("2") != agent.PendingUnsent {
		t.Errorf("pending = %q, want unsent", r.pending("2"))
	}
}

// The report's own sender finds the lock taken, and the holder is on its way out.
func TestReportFiledAsDeliverExits(t *testing.T) {
	r := newDeliverRig(t)
	r.report("%2", "first")
	done := make(chan struct{})
	r.m.onEnter = func() {
		r.m.onEnter = nil
		go func() {
			defer close(done)
			for r.pending("2") != "" {
				time.Sleep(100 * time.Microsecond)
			}
			r.report("%3", "late")
			_ = Deliver(r.state, r.data)
		}()
	}
	if err := Deliver(r.state, r.data); err != nil {
		t.Fatal(err)
	}
	<-done
	// Whichever of the two took the late one is finished once the lock is free.
	if err := Deliver(r.state, r.data); err != nil {
		t.Fatal(err)
	}
	for r.pending("3") != "" {
		time.Sleep(time.Millisecond)
	}
	r.m.mu.Lock()
	defer r.m.mu.Unlock()
	r.wantSent("[report] w2 done: first", "[report] w3 done: late")
}

func TestReportReplacedWhileTyping(t *testing.T) {
	r := newDeliverRig(t)
	r.report("%2", "first")
	r.m.onType = func() { r.m.onType = nil; r.report("%2", "second") }
	r.steps(8)
	r.wantSent("[report] w2 done: first", "[report] w2 done: second")
}

func TestServerGoneKeepsReport(t *testing.T) {
	r := newDeliverRig(t)
	r.report("%2", "it works")
	r.m.gone = true
	if err := Deliver(r.state, r.data); err != nil {
		t.Fatal(err)
	}
	r.wantHeld("server gone")
}

func TestVimNormalModeIsLeftFirst(t *testing.T) {
	settings := func(r *deliverRig) {
		put(t, filepath.Join(os.Getenv("CLAUDE_CONFIG_DIR"), "settings.json"), `{"editorMode": "vim"}`)
	}
	r := newDeliverRig(t)
	settings(r)
	r.m.normal = true
	r.report("%2", "it works")
	r.steps(6)
	if !slices.Equal(r.m.keys, []string{"i", "[report] w2 done: it works"}) {
		t.Errorf("typed %q", r.m.keys)
	}
	r.wantSent("[report] w2 done: it works")
	// The settings say vim but this session has it off: the i comes out again, once.
	// Woken, then the user writes, sends, and leaves normal mode on again.
	r = newDeliverRig(t)
	settings(r)
	r.m.normal = true
	r.report("%2", "it works")
	r.steps(2) // presses i
	r.m.box = "my message"
	r.steps(1)
	r.m.box, r.m.normal = "", true
	r.steps(6)
	r.wantSent("[report] w2 done: it works")
	r = newDeliverRig(t)
	settings(r)
	r.m.foot = claudeNormal
	r.report("%2", "it works")
	r.steps(8)
	if !slices.Equal(r.m.keys, []string{"i", "\x7f"}) || r.m.box != "" || len(r.m.sent) != 0 {
		t.Errorf("typed %q, box %q, sent %q", r.m.keys, r.m.box, r.m.sent)
	}
}

func TestMenuInTheGapNoEnter(t *testing.T) {
	const text = "[report] w2 done: it works"
	for name, screen := range map[string]string{
		"below": claudeScreen(text, "  ❯ notes.md\n    other.md\n"),
		"above": strings.Replace(claudeScreen(text, claudeFoot), "done.\n\n", "done.\n\n  \x1b[38;5;153m❯ /model\x1b[39m   Switch model\n    /memory\n", 1),
	} {
		r := newDeliverRig(t)
		r.report("%2", "it works")
		r.m.onType = func() { r.m.screen = screen }
		r.steps(5)
		r.wantSent()
		if r.pending("2") != agent.PendingUnsent {
			t.Errorf("menu %s: pending = %q, want unsent", name, r.pending("2"))
		}
	}
	// A message sent before, right above the box, is no menu.
	b, _ := findBox(agent.KindClaude, parseStyled("❯ [report] w1 done: x\n"+claudeScreen("", claudeFoot)[len("\x1b[38;5;248m⏺\x1b[39m All done.\n\n"):]))
	if b.menu() || !b.empty(agent.KindClaude) {
		t.Error("an earlier message was taken for a menu")
	}
}

func TestMoveInProgressHoldsReports(t *testing.T) {
	r := newDeliverRig(t)
	r.report("%2", "it works")
	unlock, err := lockMove(r.data)
	if err != nil {
		t.Fatal(err)
	}
	r.role("%99") // the orchestrator isn't here yet
	r.steps(5)
	r.wantHeld("move running")
	r.role("%1")
	unlock()
	r.steps(5)
	r.wantSent("[report] w2 done: it works")
}

func TestWatchRestartsAfterACrashWhileTyping(t *testing.T) {
	r := newDeliverRig(t)
	r.report("%2", "it works")
	if err := r.d.mark("2", agent.PendingWaiting, agent.PendingTyping); err != nil {
		t.Fatal(err)
	}
	startDeliver = func(string) {
		if err := Deliver(r.state, r.data); err != nil {
			t.Error(err)
		}
	}
	if err := NotifyOutOfUsage(r.data, nil); err != nil {
		t.Fatal(err)
	}
	if r.pending("2") != agent.PendingUnsent || len(r.m.keys) != 0 {
		t.Errorf("pending %q, typed %q; want unsent, nothing typed", r.pending("2"), r.m.keys)
	}
	// Its worker quits: the card still says so, for a day.
	dir := agent.ReportsDir(r.data)
	agent.PruneReports(dir, []string{"%1"})
	if r.pending("2") != agent.PendingUnsent {
		t.Error("unsent report pruned at once")
	}
	_ = agent.UpdateReport(dir, "2", func(rec *agent.Report) *agent.Report {
		rec.PendingAt = time.Now().Add(-25 * time.Hour).UnixNano()
		return rec
	})
	agent.PruneReports(dir, []string{"%1"})
	if agent.ReadReport(dir, "2") != nil {
		t.Error("unsent report kept forever")
	}
}

func TestPendingSurvivesPruneNotShip(t *testing.T) {
	r := newDeliverRig(t)
	r.report("%2", "it works")
	dir := agent.ReportsDir(r.data)
	agent.PruneReports(dir, []string{"%1"}) // the worker quit; a dashboard refreshed
	if r.pending("2") != agent.PendingWaiting {
		t.Error("pruned before delivery")
	}
	if err := agent.RemoveReport(dir, "2"); err != nil { // shipped
		t.Fatal(err)
	}
	r.steps(4)
	if len(r.m.keys) != 0 {
		t.Errorf("typed %q after ship", r.m.keys)
	}
}

func TestReportLineClosesCompletionMenus(t *testing.T) {
	for msg, want := range map[string]string{"see @notes.md": " ", "proof in /plans": " ", "all good": ""} {
		if got := reportLine("am", agent.Report{Window: "w", Status: "done", Msg: msg}); got != "[report] w done: "+msg+want {
			t.Errorf("%q", got)
		}
	}
}

// A real tmux: what is in front of a pane, and the keys a report sends.
func TestTmuxFront(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("no tmux")
	}
	sock, err := os.MkdirTemp("/tmp", "am") // short: socket paths are limited
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMUX", "")
	t.Setenv("TMUX_TMPDIR", sock)
	t.Cleanup(func() { _, _ = tmuxOut("kill-server"); os.RemoveAll(sock) })
	claude := filepath.Join(sock, "claude") // named like the CLI
	if err := os.Symlink("/bin/sleep", claude); err != nil {
		t.Fatal(err)
	}
	wait := func(id string, ok func(cmd string) bool) string {
		cmd := ""
		for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
			if _, cmd, err = (tmuxMux{}).front(id); err == nil && ok(cmd) {
				return cmd
			}
		}
		t.Errorf("front = %q, %v", cmd, err)
		return cmd
	}
	isClaude := func(cmd string) bool { return classifyCmd(cmd) == agent.KindClaude }
	id, err := tmuxOut("-f", "/dev/null", "new-session", "-d", "-P", "-F", "#{pane_id}", "-s", "s", "exec /bin/bash --norc -i")
	if err != nil {
		t.Fatal(err)
	}
	wait(id, isShell)
	if _, err := tmuxOut("send-keys", "-t", id, claude+" 60", "Enter"); err != nil {
		t.Fatal(err)
	}
	wait(id, isClaude)
	if _, err := tmuxOut("send-keys", "-t", id, "C-z"); err != nil {
		t.Fatal(err)
	}
	wait(id, isShell) // suspended: its shell is in front
	wrapped, err := tmuxOut("new-window", "-d", "-P", "-F", "#{pane_id}", claude+" 60; true")
	if err != nil {
		t.Fatal(err)
	}
	wait(wrapped, isClaude)
}
