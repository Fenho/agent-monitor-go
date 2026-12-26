package tmux

import (
	"strings"
	"testing"

	"github.com/Fenho/agent-monitor-go/internal/agent"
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
		{"agy insert", agent.KindAntigravity, agyScreen("", agyFoot), true, modeInsert},
		{"agy normal", agent.KindAntigravity, agyScreen("", "\x1b[38;5;103m? for shortcuts    \x1b[38;5;215mauto\x1b[38;5;103m · Model\n"), true, modeNormal},
	} {
		b, ok := findBox(c.kind, parseStyled(c.screen))
		if got := b.mode(c.kind, c.vim); !ok || got != c.want {
			t.Errorf("%s: mode = %v (box %v), want %v", c.name, got, ok, c.want)
		}
	}
}
