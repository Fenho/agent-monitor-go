package tmux

import (
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"

	"github.com/Fenho/agent-monitor-go/internal/agent"
	"github.com/Fenho/agent-monitor-go/internal/state"
)

// Screens as the CLIs draw them (Claude Code 2.1.358, Codex 0.179, agy 1.6.4,
// captured with styling from scratch sessions), with made-up text.

var rule = strings.Repeat("─", 60)

const (
	claudeFoot   = "\x1b[39m  \x1b[38;5;39m~/work \x1b[38;5;213mModel\x1b[39m\n  \x1b[38;5;248m-- INSERT -- ⏸ manual mode on\x1b[39m\n"
	claudeNormal = "\x1b[39m  \x1b[38;5;39m~/work \x1b[38;5;213mModel\x1b[39m\n  \x1b[38;5;248m⏸ manual mode on\x1b[39m\n"
	codexFoot    = "\x1b[39m  \x1b[38;5;223mModel low\x1b[39m · \x1b[38;5;151m~/work\x1b[39m\n  \x1b[1m←\x1b[0m for agents · \x1b[1m?\x1b[0m for shortcuts\n"
	agyFoot      = "\x1b[1m\x1b[38;5;103m-- INSERT --\x1b[0m \x1b[38;5;103m? for shortcuts\x1b[39m          \x1b[38;5;215mauto\x1b[38;5;103m · Model · medium\n"
)

func claudeScreen(box, foot string) string {
	return "\x1b[38;5;248m⏺\x1b[39m All done.\n\n\x1b[38;5;244m" + rule + "\n\x1b[39m❯\u00a0" + box + "\n\x1b[38;5;244m" + rule + "\n" + foot
}

func codexScreen(box, foot string) string {
	return "• All done.\n\n\x1b[38;5;244m" + rule + "\n\x1b[1m\x1b[39m›\x1b[0m " + box + "\n\x1b[38;5;244m" + rule + "\n" + foot
}

// Codex 0.180 shades its box instead of drawing lines. tmux leaves out the
// spaces at the end of a row, so a blank shaded row is an empty line under a
// background that runs on.
const (
	shade           = "\x1b[38;2;221;221;221m\x1b[48;2;57;57;71m"
	shadedFoot      = "  \x1b[38;2;246;226;183mModel low\x1b[39m · \x1b[38;2;171;223;167m~/work\x1b[39m\n  \x1b[1m←\x1b[0m for agents · \x1b[1m?\x1b[0m for shortcuts          \x1b[38;5;2mINSERT\x1b[39m\n"
	codexHint       = "\x1b[2mAsk Codex to do anything\x1b[0m" + shade
	shadedMessage   = shade + "\n\x1b[1;2m›\x1b[0m" + shade + " an earlier message\n\n\x1b[39m\x1b[49m\n"
	shadedPicker    = "• All done.\n\n\x1b[48;2;57;57;71m\n  \x1b[1mSelect Model\x1b[0m\x1b[48;2;57;57;71m\n\n\x1b[1m\x1b[38;2;0;0;46m\x1b[48;2;99;168;248m› 1. Model\x1b[0m\x1b[48;2;57;57;71m\n  2. Other\n\n\x1b[49m  \x1b[1menter\x1b[0;2m select · \x1b[0;1mesc\x1b[0;2m back\x1b[0m\n"
	shadedQuestion  = shadedMessage + "  \x1b[1mWould you like to run the following command?\x1b[0m\n\n  $ touch x\n\n\x1b[1;7m› 1. Yes, proceed (y)\n\x1b[0m  2. No\n\n  \x1b[2mPress enter to confirm\x1b[0m\n"
	shadedSlashMenu = "\x1b[1m\x1b[38;2;0;0;46m\x1b[48;2;99;168;248m› /status   \x1b[0m\x1b[38;2;0;0;46m\x1b[48;2;99;168;248mshow usage\x1b[1m\n\x1b[0m  /exit      \x1b[2mexit\x1b[0m\n"
)

// lowUsage is what Codex prints right above its box when usage is low.
var lowUsage = strings.Repeat(" ", 30) + "\x1b[33m⚠ 5h limit: 18% left · resets at 9:58 PM · /status\x1b[39m\n"

func shadedBox(box, foot string) string {
	return shade + "\n\x1b[1m›\x1b[0m" + shade + " " + box + "\n\n\x1b[39m\x1b[49m" + foot
}

func shadedScreen(box, foot string) string { return "• All done.\n\n" + shadedBox(box, foot) }

// rexShaded is the same screen as Rex writes it: each row styled on its own, a
// row's empty end erased (X) and skipped (C).
func rexShaded(box, foot string) string {
	const bg = "\x1b[0m\x1b[48;2;57;57;71m"
	pad := bg + "\x1b[80X\x1b[80C\x1b[0m\r\n"
	return "• All done.\r\n\r\n" + pad + "\x1b[0m\x1b[1m\x1b[48;2;57;57;71m›" + bg + " " + box + bg + "\x1b[40X\x1b[40C\x1b[0m\r\n" + pad + strings.ReplaceAll(foot, "\n", "\r\n")
}

// The end of the last row of Codex's side panel. It offers the keys to go there
// only while the chat has the focus.
const (
	panelIdle    = "\x1b[1m⌃x s\x1b[0m focus sidebar"
	panelFocused = "\x1b[1mesc\x1b[0m close · \x1b[1m↑/↓\x1b[0m read"
)

// withPanel draws a screen of Codex's as it is beside a file: 60 columns of
// chat, a dim bar down every row, the file.
func withPanel(screen, hint string) string {
	var b strings.Builder
	lines := parseStyled(strings.TrimRight(screen, "\r\n"))
	for i, l := range lines {
		put := func(c cell) {
			b.WriteString("\x1b[0m")
			if c.dim {
				b.WriteString("\x1b[2m")
			}
			for _, colour := range []string{c.fg, c.bg} {
				if colour != "" {
					b.WriteString("\x1b[" + colour + "m")
				}
			}
			b.WriteRune(c.r)
		}
		width := 0
		for _, c := range l {
			put(c)
			width += lipgloss.Width(string(c.r))
		}
		for ; width < 60; width++ {
			put(cell{r: ' ', bg: shadeOf(l)})
		}
		right := "\x1b[38;5;2m+a │ row of the file\x1b[39m"
		if i == len(lines)-1 {
			right = hint
		}
		b.WriteString("\x1b[0m\x1b[2m│\x1b[0m " + right + "\n")
	}
	return b.String()
}

func agyScreen(box, foot string) string {
	return "  All done.\n\n\x1b[38;5;239m" + rule + "\n\x1b[38;5;111m>\x1b[39m " + box + "\n\x1b[38;5;239m" + rule + "\n" + foot
}

const (
	claudeQuestion = " \x1b[1mBash command\x1b[0m\n   touch x\n\n \x1b[39mDo you want to proceed?\n \x1b[38;5;153m❯ \x1b[38;5;248m1. \x1b[38;5;153mYes\x1b[39m\n   \x1b[38;5;248m2. \x1b[39mNo\n\n \x1b[38;5;248mesc to cancel\x1b[39m\n"
	codexQuestion  = "  \x1b[1mWould you like to run the following command?\x1b[0m\n\n  $ touch x\n\n\x1b[1;7m› 1. Yes, proceed (y)\n\x1b[0m  2. No (\x1b[1mesc\x1b[0m)\n\n  \x1b[2mPress \x1b[0;1menter\x1b[0;2m to confirm\n"
	agyMenu        = "\x1b[1mQuota limit reached\x1b[0m\n\n\x1b[38;5;111m> Upgrade\x1b[39m\n  Not now\n\n\x1b[38;5;215mauto\x1b[38;5;103m · Model\n"
)

type screenCase struct {
	name, screen string
	empty        bool
}

func checkScreens(t *testing.T, kind agent.Kind, cases []screenCase) {
	t.Helper()
	for _, c := range cases {
		if got := promptEmpty(kind, c.screen); got != c.empty {
			t.Errorf("%s: empty = %v, want %v", c.name, got, c.empty)
		}
	}
}

func TestPromptEmptyClaude(t *testing.T) {
	named := "\x1b[0m\x1b[38;2;136;136;136m" + rule + " my-session ─\x1b[0m\r\n❯\u00a0\x1b[0m\x1b[2mTry\x1b[1C\"fix it\"\x1b[0m\r\n\x1b[0m\x1b[38;2;136;136;136m" + rule + "\x1b[0m\r\n\x1b[2C-- INSERT --"
	checkScreens(t, agent.KindClaude, []screenCase{
		{"empty", claudeScreen("", claudeFoot), true},
		{"empty while working", strings.Replace(claudeScreen("", claudeFoot), "❯", "\x1b[38;5;248m❯", 1), true},
		{"Rex, named session", named, true},
		{"one line", claudeScreen("half a draft", claudeFoot), false},
		{"several lines", claudeScreen("first\n\n  third, long enough\n  to wrap", claudeFoot), false},
		{"first line blank", claudeScreen("\n  second", claudeFoot), false},
		{"a rule in the draft", claudeScreen("text\n  "+rule+"\n  more", claudeFoot), false},
		{"draft with a dim suggestion after it", claudeScreen("ref\x1b[2mactor it\x1b[0m", claudeFoot), false},
		{"pasted text", claudeScreen("[Pasted text #1 +40 lines]", claudeFoot), false},
		{"image", claudeScreen("[Image #1]", claudeFoot), false},
		{"shell mode", strings.Replace(claudeScreen("", claudeFoot), "❯", "!", 1), false},
		{"menu", claudeQuestion, false},
		{"menu under the box", claudeScreen("", "  ❯ task one\n    task two\n"), false},
		{"unknown", "some other program\n> \n", false},
		{"nothing", "", false},
	})
}

func TestPromptEmptyCodex(t *testing.T) {
	checkScreens(t, agent.KindCodex, []screenCase{
		{"empty", codexScreen("", codexFoot), true},
		{"one line", codexScreen("half a draft", codexFoot), false},
		{"several lines", codexScreen("first\n\n  third", codexFoot), false},
		{"pasted text", codexScreen("\x1b[38;5;6m[Pasted Content 1390 chars]\x1b[39m", codexFoot), false},
		{"image", codexScreen("\x1b[38;5;6m[Image #1]\x1b[39m", codexFoot), false},
		{"shell mode", strings.Replace(codexScreen("", codexFoot), "›", "!", 1), false},
		{"menu", codexQuestion, false},
		{"unknown", "$ \n", false},
	})
}

func TestPromptEmptyCodexShaded(t *testing.T) {
	const rexHint = "\x1b[0m\x1b[2m\x1b[48;2;57;57;71mAsk Codex to do anything"
	wrapped := strings.TrimSpace(strings.Repeat("word ", 11)) + "\n  " + strings.TrimSpace(strings.Repeat("word ", 5))
	normal := strings.Replace(shadedFoot, "INSERT", "NORMAL", 1)
	noMode := "  Model low · ~/work\n"
	for _, c := range []struct {
		name, screen string
		found, empty bool
	}{
		{"placeholder", shadedScreen(codexHint, shadedFoot), true, true},
		{"no placeholder: a draft scrolled out of sight", shadedScreen("", shadedFoot), true, false},
		{"whitespace only", shadedScreen("   ", shadedFoot), true, false},
		{"normal mode", shadedScreen(codexHint, normal), true, true},
		{"mode missing", shadedScreen(codexHint, noMode), true, true},
		{"at the top of the screen", shadedBox(codexHint, shadedFoot), true, true},
		{"256 colours", strings.ReplaceAll(shadedScreen(codexHint, shadedFoot), "48;2;57;57;71", "48;5;236"), true, true},
		{"colon colours", strings.ReplaceAll(shadedScreen(codexHint, shadedFoot), "48;2;57;57;71", "48:2::57:57:71"), true, true},
		{"basic colours", strings.ReplaceAll(shadedScreen(codexHint, shadedFoot), "48;2;57;57;71", "100"), true, true},
		{"right under an earlier message", shadedMessage + shadedBox(codexHint, shadedFoot), true, true},
		{"rules in the conversation", rule + "\n" + rule + "\n\n" + shadedBox(codexHint, shadedFoot), true, true},
		{"an old bordered box above", rule + "\n› \n" + rule + "\n\n" + shadedBox(codexHint, shadedFoot), true, true},
		{"an old bordered box above a draft", rule + "\n› \n" + rule + "\n\n" + shadedBox("\n  second", shadedFoot), true, false},
		{"an old bordered box above a menu", rule + "\n› \n" + rule + "\n\n" + shadedPicker, false, false},
		{"one line", shadedScreen("half a draft", shadedFoot), true, false},
		{"several lines", shadedScreen("first\n\n    third", shadedFoot), true, false},
		{"first line blank", shadedScreen("\n  second", shadedFoot), true, false},
		{"wrapped", shadedScreen(wrapped, shadedFoot), true, false},
		{"pasted text", shadedScreen("\x1b[38;5;6m[Pasted Content 1390 chars]\x1b[39m", shadedFoot), true, false},
		{"history search", shadedScreen(codexHint, "  Model low · ~/work\n  \x1b[2mreverse-i-search: \x1b[0m\n"), true, false},
		{"slash menu", "• All done.\n\n" + shadedSlashMenu + shadedBox("/", shadedFoot), false, false},
		{"help over an empty box", "  Keyboard shortcuts\n\n  /keymap customize\n" + shadedBox(codexHint, "  Model low · ~/work\n  ? / esc close\n"), false, false},
		{"usage notice", "• All done.\n\n" + lowUsage + shadedBox(codexHint, shadedFoot), true, true},
		{"usage notice at the top of the screen", lowUsage + shadedBox(codexHint, shadedFoot), true, true},
		{"usage notice, Rex", strings.Replace(rexShaded(rexHint, shadedFoot), "done.\r\n\r\n", "done.\r\n\r\n\x1b[30C\x1b[0m\x1b[38;5;3m⚠ 5h limit: 18% left\x1b[0m\r\n", 1), true, true},
		{"usage notice, typed text", "• All done.\n\n" + lowUsage + shadedBox("half a draft", shadedFoot), true, false},
		{"usage notice under a hint", "  Local  \x1b[1m⌃x b\x1b[0;2m cycle\x1b[0m\n" + lowUsage + shadedBox(codexHint, shadedFoot), true, true},
		{"usage notice under a reply", "• All done.\n" + lowUsage + shadedBox(codexHint, shadedFoot), true, true},
		{"usage notice under a menu", "• All done.\n\n" + shadedSlashMenu + lowUsage + shadedBox(codexHint, shadedFoot), true, false},
		{"usage notice over a menu", "• All done.\n\n" + lowUsage + shadedSlashMenu + shadedBox(codexHint, shadedFoot), false, false},
		{"a warning at the left", "• All done.\n\n  ⚠ Something to read\n" + shadedBox(codexHint, shadedFoot), false, false},
		{"other text at the right", "• All done.\n\n" + strings.Replace(lowUsage, "⚠ ", "", 1) + shadedBox(codexHint, shadedFoot), false, false},
		{"a shaded warning", "• All done.\n\n\x1b[48;5;236m" + strings.TrimSuffix(lowUsage, "\n") + "\x1b[49m\n" + shadedBox(codexHint, shadedFoot), false, false},
		{"shell mode", strings.Replace(shadedScreen("", shadedFoot), "›", "!", 1), false, false},
		{"picker", shadedPicker, false, false},
		{"question", shadedQuestion, false, false},
		{"earlier message, no box", shadedMessage + "• All done.\n", false, false},
		{"earlier message, not dim", strings.Replace(shadedMessage, "1;2m", "1m", 1) + "• All done.\n", false, false},
		{"earlier message, not dim, indented reply", strings.Replace(shadedMessage, "1;2m", "1m", 1) + "  All done.\n", false, false},
		{"earlier message at the bottom", shadedMessage, false, false},
		{"text under the footer", shadedScreen(codexHint, shadedFoot) + "\n  more\n", false, false},
		{"no footer rows, a reply", shadedScreen(codexHint, "• All done.\n"), false, false},
		{"not shaded", "• All done.\n\n\n› \n\n" + shadedFoot, false, false},
		{"Rex, placeholder", rexShaded(rexHint, shadedFoot), true, true},
		{"Rex, one line", rexShaded("half a draft", shadedFoot), true, false},
		{"Rex, whitespace only", rexShaded("   ", shadedFoot), true, false},
		{"Rex, earlier message, no box", strings.Replace(rexShaded("old", "\n• All done.\n"), "[1m", "[1m\x1b[2m", 1), false, false},
	} {
		b, found := findBox(agent.KindCodex, parseStyled(c.screen))
		if found != c.found {
			t.Errorf("%s: found = %v, want %v", c.name, found, c.found)
		}
		if got := found && b.empty(agent.KindCodex); got != c.empty {
			t.Errorf("%s: empty = %v, want %v", c.name, got, c.empty)
		}
	}
	b, _ := findBox(agent.KindCodex, parseStyled(shadedScreen(wrapped, shadedFoot)))
	if !b.holdsOnly(strings.TrimSpace(strings.Repeat("word ", 16))) {
		t.Errorf("wrapped text reads as %q", b.text())
	}
	for _, k := range []agent.Kind{agent.KindClaude, agent.KindAntigravity} {
		if promptEmpty(k, strings.Replace(shadedScreen("", shadedFoot), "›", string(promptChar[k]), 1)) {
			t.Errorf("%s: a shaded block was taken for its box", k)
		}
	}
}

// Codex can show a file beside the chat.
func TestPromptEmptyCodexPanel(t *testing.T) {
	free := shadedScreen(codexHint, shadedFoot)
	longFoot := "  Model low · ~/a/long/folder\n  and/more · Context 100% left\n" + strings.SplitAfter(shadedFoot, "\n")[1]
	table := "• All done.\n\n  \x1b[2m│\x1b[0m a \x1b[2m│\x1b[0m\n  \x1b[2m│\x1b[0m b \x1b[2m│\x1b[0m\n\n"
	covered := strings.Split(withPanel(free, panelIdle), "\n")
	covered[0] = "• All done.        ─ ⌃x · Conversation ───────────────────────────────"
	for _, c := range []struct {
		name, screen string
		found, empty bool
	}{
		{"empty", withPanel(free, panelIdle), true, true},
		{"footer on three rows", withPanel(shadedScreen(codexHint, longFoot), panelIdle), true, true},
		{"hint cut short", withPanel(free, panelIdle+" …"), true, true},
		{"wide characters in the reply", withPanel("• All ✅ done 日本.\n\n"+shadedBox(codexHint, shadedFoot), panelIdle), true, true},
		{"table in the reply", withPanel(table+shadedBox(codexHint, shadedFoot), panelIdle), true, true},
		{"usage notice", withPanel(strings.Repeat(" ", 24)+"⚠ 5h limit: only 5% left\n"+shadedBox(codexHint, shadedFoot), panelIdle), true, true},
		{"borders", withPanel(strings.ReplaceAll(codexScreen("\x1b[2mAsk Codex to do anything\x1b[0m", codexFoot), rule, rule[:3*58]), panelIdle), true, true},
		{"typed text", withPanel(shadedScreen("half a draft", shadedFoot), panelIdle), true, false},
		{"a bar in the typed text", withPanel(shadedScreen("a \x1b[2m│\x1b[0m"+shade+" b", shadedFoot), panelIdle), true, false},
		{"slash menu", withPanel("• All done.\n\n"+shadedSlashMenu+shadedBox("/", shadedFoot), "back · hide pane"), false, false},
		{"slash menu, hint still there", withPanel("• All done.\n\n"+shadedSlashMenu+shadedBox("/", shadedFoot), panelIdle), false, false},
		{"help", withPanel("  Keyboard shortcuts\n\n  /keymap customize\n"+shadedBox(codexHint, "  Model low · ~/work\n  ? / esc close\n"), panelIdle), false, false},
		{"picker", withPanel(shadedPicker, panelIdle), false, false},
		{"history search", withPanel(shadedScreen(codexHint, "  Model low · ~/work\n  reverse-i-search: \n"), panelIdle), true, false},
		{"panel focused", withPanel(shadedScreen("", "  Model low · ~/work\n   \n"), panelFocused), false, false},
		{"panel focused, placeholder left", withPanel(free, panelFocused), false, false},
		{"panel focused, borders", withPanel(strings.ReplaceAll(codexScreen("\x1b[2mAsk Codex to do anything\x1b[0m", codexFoot), rule, rule[:3*58]), panelFocused), false, false},
		{"no hint", withPanel(free, ""), false, false},
		{"the hint's words only in the chat", withPanel(shadedScreen(codexHint, "  focus sidebar\n"), ""), false, false},
		{"two bars", strings.ReplaceAll(withPanel(free, "+a │ "+panelIdle), "+a │", "+a \x1b[0;2m│\x1b[0m"), false, false},
		{"key menu over the panel", strings.Join(covered, "\n"), false, false},
		{"no panel, a table in the reply", table + shadedBox(codexHint, shadedFoot), true, true},
		{"no panel, a bar in the typed text", shadedScreen("a │ b", shadedFoot), true, false},
	} {
		b, found := findBox(agent.KindCodex, parseStyled(c.screen))
		if found != c.found {
			t.Errorf("%s: found = %v, want %v", c.name, found, c.found)
		}
		if got := found && b.empty(agent.KindCodex); got != c.empty {
			t.Errorf("%s: empty = %v, want %v", c.name, got, c.empty)
		}
	}
	for want, foot := range map[inputMode]string{modeInsert: shadedFoot, modeNormal: strings.Replace(shadedFoot, "INSERT", "NORMAL", 1)} {
		b, _ := findBox(agent.KindCodex, parseStyled(withPanel(shadedScreen(codexHint, foot), panelIdle)))
		if got := b.mode(agent.KindCodex, true); got != want {
			t.Errorf("mode = %v, want %v", got, want)
		}
	}
	b, _ := findBox(agent.KindCodex, parseStyled(withPanel(shadedScreen("[report] w2 done:\n  it works", shadedFoot), panelIdle)))
	if !b.holdsOnly("[report] w2 done: it works") {
		t.Errorf("wrapped report reads as %q", b.text())
	}
}

// What a file beside the chat says is not what Codex is doing.
func TestCodexStateIgnoresPanel(t *testing.T) {
	const working = "• Working (12s • esc to interrupt)\n\n"
	const old = "old shell line\nanother\n"
	free := shadedScreen(codexHint, shadedFoot)
	for _, c := range []struct {
		name, chat, file, hint, over string
		want                         state.State
	}{
		{"timer in the file", free, "esc to interrupt", panelIdle, "", state.Idle},
		{"timer in the file, under scrollback", free, "esc to interrupt", panelIdle, old, state.Idle},
		{"timer in the file, panel focused", free, "esc to interrupt", panelFocused, old, state.Idle},
		{"command question in the file", free, "Would you like to run the following command?", panelIdle, "", state.Idle},
		{"edit question in the file", free, "Would you like to make the following edits?", panelIdle, "", state.Idle},
		{"spinner in the file", free, "✢ Baking… (12s · ↓ 1k tokens)", panelIdle, "", state.Idle},
		{"footer hint in the panel", free, "x", panelIdle + " · esc to cancel", "", state.Idle},
		{"chat working", working + shadedBox(codexHint, shadedFoot), "x", panelIdle, old, state.Thinking},
		{"chat asking", shadedQuestion, "x", panelIdle, old, state.Waiting},
		{"task list on the left, chat working on the right", "  › ○ a task\n    Ready\n\n", "• Working (12s • esc to interrupt)", "", "", state.Thinking},
	} {
		screen := strings.ReplaceAll(withPanel(c.chat, c.hint), "a │ row of the file", c.file)
		var plain strings.Builder
		for _, l := range parseStyled(screen) {
			plain.WriteString(l.String() + "\n")
		}
		if got := paneState(agent.KindCodex, c.over+plain.String()); got != c.want {
			t.Errorf("%s: state = %s, want %s", c.name, got.Name(), c.want.Name())
		}
	}
	// No panel: a table in the reply hides nothing.
	if got := paneState(agent.KindCodex, "› hi\n\n│ a │ esc to interrupt │\n\n› \n\n  Model low\n"); got != state.Thinking {
		t.Errorf("table: state = %s", got.Name())
	}
}

func TestPromptEmptyAgy(t *testing.T) {
	checkScreens(t, agent.KindAntigravity, []screenCase{
		{"empty", agyScreen("", agyFoot), true},
		{"one line", agyScreen("half a draft", agyFoot), false},
		{"several lines", agyScreen("first\n\n  third", agyFoot), false},
		{"pasted text", agyScreen("[Pasted text #1 +40 lines]", agyFoot), false},
		{"image, listed above an empty box", strings.Replace(agyScreen("", agyFoot), "\n\n", "\n\x1b[38;5;110m  ▸ 📎 1 media attached\x1b[39m\n", 1), false},
		{"shell mode", strings.Replace(agyScreen("", agyFoot), ">", "!", 1), false},
		{"menu under an empty box", agyScreen("", agyMenu), false},
		{"unknown", "loading\n", false},
	})
}

// Grey placeholder text is not a draft.
func TestPlaceholderIsEmptyClaude(t *testing.T) {
	checkScreens(t, agent.KindClaude, []screenCase{{"placeholder", claudeScreen("\x1b[2mTry \"fix typecheck errors\"\x1b[0m", claudeFoot), true}})
}

func TestPlaceholderIsEmptyCodex(t *testing.T) {
	checkScreens(t, agent.KindCodex, []screenCase{{"placeholder", codexScreen("\x1b[2mAsk Codex to do anything\x1b[0m", codexFoot), true}})
}

// agy's isn't dim: it has the muted colour of the status line.
func TestPlaceholderIsEmptyAgy(t *testing.T) {
	checkScreens(t, agent.KindAntigravity, []screenCase{{"placeholder", agyScreen("\x1b[38;5;103mAuto mode: edits auto-approved\x1b[39m", agyFoot), true}})
}

func TestInputMode(t *testing.T) {
	for _, c := range []struct {
		name   string
		kind   agent.Kind
		screen string
		vim    bool
		want   inputMode
	}{
		{"claude insert", agent.KindClaude, claudeScreen("", claudeFoot), true, modeInsert},
		{"claude normal", agent.KindClaude, claudeScreen("", claudeNormal), true, modeNormal},
		{"claude, no vim keys", agent.KindClaude, claudeScreen("", claudeNormal), false, modeInsert},
		{"claude visual", agent.KindClaude, claudeScreen("", "  -- VISUAL -- ⏸ manual mode on\n"), true, modeUnsure},
		{"claude, a hint over the mode", agent.KindClaude, claudeScreen("", "  paste again to expand\n"), true, modeUnsure},
		{"codex, no vim keys", agent.KindCodex, codexScreen("", codexFoot), false, modeInsert},
		{"codex insert", agent.KindCodex, codexScreen("", "  ? for shortcuts    INSERT\n"), true, modeInsert},
		{"codex normal, set with /vim", agent.KindCodex, codexScreen("", "  ? for shortcuts    NORMAL · 1 warning\n"), false, modeNormal},
		{"codex, mode cut off", agent.KindCodex, codexScreen("", codexFoot), true, modeUnsure},
		{"codex shaded, insert", agent.KindCodex, shadedScreen(codexHint, shadedFoot), true, modeInsert},
		{"codex shaded, normal", agent.KindCodex, shadedScreen(codexHint, strings.Replace(shadedFoot, "INSERT", "NORMAL", 1)), true, modeNormal},
		{"codex shaded, mode missing", agent.KindCodex, shadedScreen(codexHint, "  Model low · ~/work\n"), true, modeUnsure},
		{"codex shaded, no vim keys", agent.KindCodex, shadedScreen(codexHint, "  Model low · ~/work\n"), false, modeInsert},
		{"agy insert", agent.KindAntigravity, agyScreen("", agyFoot), true, modeInsert},
		{"agy normal", agent.KindAntigravity, agyScreen("", "\x1b[38;5;103m? for shortcuts    \x1b[38;5;215mauto\x1b[38;5;103m · Model\n"), true, modeNormal},
	} {
		b, ok := findBox(c.kind, parseStyled(c.screen))
		if got := b.mode(c.kind, c.vim); !ok || got != c.want {
			t.Errorf("%s: mode = %v (box %v), want %v", c.name, got, ok, c.want)
		}
	}
}
