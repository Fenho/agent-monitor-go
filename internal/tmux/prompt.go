package tmux

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/Fenho/agent-monitor-go/internal/agent"
)

// Reading a CLI's prompt off its screen, to know whether the user has
// something there. Everything here fails towards "not empty".
// ponytail: string matching on CLI UI (Claude Code 2.1, Codex 0.179, agy 1.6);
// a new layout holds reports, and the orchestrator's card says so.

// cell is one character on screen, with the styling that tells placeholder
// text from typed text.
type cell struct {
	r   rune
	dim bool
	fg  string // SGR colour parameters, "" for the default
}

type line []cell

func (l line) String() string {
	var b strings.Builder
	for _, c := range l {
		b.WriteRune(c.r)
	}
	return strings.TrimRight(b.String(), " \u00a0")
}

// parseStyled turns a styled capture into lines of cells. tmux lets a style run
// on into the next line; Rex writes runs of spaces as "cursor forward".
func parseStyled(s string) []line {
	lines := []line{nil}
	var cur cell
	rs := []rune(s)
	for i := 0; i < len(rs); i++ {
		switch r := rs[i]; {
		case r == '\n':
			lines = append(lines, nil)
		case r == 0x1b && i+1 < len(rs) && rs[i+1] == '[':
			j := i + 2
			for j < len(rs) && (rs[j] < 0x40 || rs[j] > 0x7e) {
				j++
			}
			if j == len(rs) {
				return lines
			}
			params := string(rs[i+2 : j])
			switch rs[j] {
			case 'm':
				cur.sgr(params)
			case 'C':
				n, _ := strconv.Atoi(params)
				for range min(max(n, 1), 1000) {
					lines[len(lines)-1] = append(lines[len(lines)-1], cell{r: ' '})
				}
			}
			i = j
		case r == 0x1b && i+1 < len(rs) && rs[i+1] == ']': // hyperlinks, titles: up to BEL or ESC \
			for i += 2; i < len(rs) && rs[i] != 0x07; i++ {
				if rs[i] == 0x1b {
					i++
					break
				}
			}
		case r == 0x1b:
			i++
		case r >= ' ':
			cur.r = r
			lines[len(lines)-1] = append(lines[len(lines)-1], cur)
		}
	}
	return lines
}

// sgr applies the parameters of one "select graphic rendition" sequence.
func (c *cell) sgr(params string) {
	ps := strings.FieldsFunc(params, func(r rune) bool { return r == ';' })
	if len(ps) == 0 {
		ps = []string{"0"}
	}
	for i := 0; i < len(ps); i++ {
		switch n, _ := strconv.Atoi(ps[i]); {
		case strings.HasPrefix(ps[i], "38:"):
			c.fg = ps[i]
		case n == 0 && !strings.Contains(ps[i], ":"):
			c.dim, c.fg = false, ""
		case n == 2:
			c.dim = true
		case n == 22:
			c.dim = false
		case n == 39:
			c.fg = ""
		case (n >= 30 && n <= 37) || (n >= 90 && n <= 97):
			c.fg = ps[i]
		case n == 38 || n == 48 || n == 58:
			skip := 0
			if i+1 < len(ps) {
				skip = map[string]int{"5": 2, "2": 4}[ps[i+1]]
			}
			if n == 38 {
				c.fg = strings.Join(ps[i:min(len(ps), i+1+skip)], ";")
			}
			i += skip
		}
	}
}

// promptChar opens the first line of each CLI's input box.
var promptChar = map[agent.Kind]rune{agent.KindClaude: '❯', agent.KindCodex: '›', agent.KindAntigravity: '>'}

// inputBox is a CLI's input box: what is in it, and the screen around it.
type inputBox struct {
	content      []line // without the prompt character
	above, below []line
}

// border is a rule across the screen. Claude writes a session's name in it.
func border(l line) bool {
	s := l.String()
	return strings.HasPrefix(s, "─") && strings.HasSuffix(s, "─") && strings.Count(s, "─") >= 10
}

// findBox finds the input box: between the last two borders on screen, from a
// line that opens with the CLI's prompt character.
func findBox(kind agent.Kind, lines []line) (inputBox, bool) {
	char, ok := promptChar[kind]
	if !ok {
		return inputBox{}, false
	}
	bottom := len(lines) - 1
	for bottom >= 0 && !border(lines[bottom]) {
		bottom--
	}
	top := bottom - 1
	for top >= 0 && !border(lines[top]) {
		top--
	}
	if top < 0 || bottom-top < 2 {
		return inputBox{}, false
	}
	first := lines[top+1]
	if len(first) == 0 || first[0].r != char || (len(first) > 1 && !unicode.IsSpace(first[1].r)) {
		return inputBox{}, false
	}
	content := append([]line{first[1:]}, lines[top+2:bottom]...)
	return inputBox{content: content, above: lines[:top], below: lines[bottom+1:]}, true
}

// menu: a list with a cursor is open next to the box, and Enter would pick from
// it. agy opens it below; Claude and Codex right above, where Claude indents
// the cursor and Codex leaves no blank line, unlike the messages sent before.
func (b inputBox) menu() bool {
	cursor := func(l line) bool {
		t := strings.TrimSpace(l.String())
		return strings.HasPrefix(t, "❯ ") || strings.HasPrefix(t, "› ") || strings.HasPrefix(t, "> ")
	}
	if slices.ContainsFunc(b.below, cursor) {
		return true
	}
	for i := len(b.above) - 1; i >= 0 && b.above[i].String() != ""; i-- {
		if s := b.above[i].String(); cursor(b.above[i]) && (s[0] == ' ' || strings.HasPrefix(s, "›")) {
			return true
		}
	}
	return false
}

// text is what the box holds, whitespace removed: where a long line wraps
// depends on the pane's width.
func (b inputBox) text() string {
	var s strings.Builder
	for _, l := range b.content {
		s.WriteString(l.String())
	}
	return squash(s.String())
}

func squash(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, s)
}

func lastLine(ls []line) line {
	for i := len(ls) - 1; i >= 0; i-- {
		if ls[i].String() != "" {
			return ls[i]
		}
	}
	return nil
}

// promptEmpty: the CLI's input box is on screen and holds nothing the user put
// there. Placeholder and suggestion text counts as nothing: it is dim, or in agy
// has the muted colour its status line ends with.
func promptEmpty(kind agent.Kind, styled string) bool {
	b, ok := findBox(kind, parseStyled(styled))
	return ok && b.empty(kind)
}

func (b inputBox) empty(kind agent.Kind) bool {
	muted := ""
	if kind == agent.KindAntigravity {
		// agy keeps the empty box while a menu shows below it, and lists
		// attached files above it.
		n := 0
		for _, l := range b.below {
			if l.String() != "" {
				n++
			}
		}
		if n > 1 || strings.Contains(lastLine(b.above).String(), "📎") {
			return false
		}
		if s := lastLine(b.below); s != nil {
			muted = s[len([]rune(s.String()))-1].fg
		}
	}
	if b.menu() {
		return false
	}
	for _, l := range b.content {
		for _, c := range l {
			placeholder := c.dim
			if kind == agent.KindAntigravity {
				placeholder = muted != "" && c.fg == muted
			}
			if !unicode.IsSpace(c.r) && !placeholder {
				return false
			}
		}
	}
	return true
}

// pastedChip is what a CLI shows in place of a long paste, whitespace removed.
var pastedChip = regexp.MustCompile(`\[Pasted(text|Content)[^\[\]]*\]`)

// holdsOnly: the box holds just text, as typed or with parts of it folded into
// paste chips. Claude makes one per kilobyte (what a terminal takes in at once)
// and shows the rest. Each chip must stand for something missing, so a paste
// of the user's after the whole text doesn't pass.
// ponytail: a chip doesn't say what is in it. A paste of the user's in that
// 1.5 s passes if it takes the place of the last piece of a folded report.
func (b inputBox) holdsOnly(text string) bool {
	size := len(text)
	got, text := b.text(), squash(text)
	if got == text {
		return true
	}
	parts := pastedChip.Split(got, -1)
	if len(parts) == 1 || len(parts)-1 > (size+1023)/1024 {
		return false
	}
	for i, p := range parts {
		parts[i] = regexp.QuoteMeta(p)
	}
	re, err := regexp.Compile("^" + strings.Join(parts, ".+") + "$")
	return err == nil && re.MatchString(text)
}

// inputMode says what typed text would do.
type inputMode int

const (
	modeUnsure inputMode = iota // hold
	modeInsert                  // it goes into the prompt
	modeNormal                  // vim normal mode: it would run as commands
)

var codexMode = regexp.MustCompile(`\b(INSERT|NORMAL|VISUAL|REPLACE)\b`)

// mode reads the vim mode off the status line. Claude and agy show only
// "-- INSERT --", so vim says whether the user has vim keys on.
func (b inputBox) mode(kind agent.Kind, vim bool) inputMode {
	s := strings.TrimSpace(lastLine(b.below).String())
	if kind == agent.KindCodex {
		m := codexMode.FindAllString(s, -1)
		switch {
		case !vim && len(m) == 0:
			return modeInsert
		case len(m) == 0:
			return modeUnsure
		case m[len(m)-1] == "INSERT":
			return modeInsert
		case m[len(m)-1] == "NORMAL":
			return modeNormal
		}
		return modeUnsure
	}
	switch {
	case strings.Contains(s, "-- INSERT --"):
		return modeInsert
	case strings.Contains(s, "-- "): // -- VISUAL --
		return modeUnsure
	case !vim:
		return modeInsert
	case strings.HasPrefix(s, "⏸") || strings.HasPrefix(s, "⏵") || strings.HasPrefix(s, "? for shortcuts"):
		return modeNormal
	}
	return modeUnsure // a hint sits where the mode shows
}

var (
	vimSetting = regexp.MustCompile(`"editorMode"\s*:\s*"vim"`)
	codexVim   = regexp.MustCompile(`(?m)^\s*vim_mode_default\s*=\s*true`)
)

// vimOn: the CLI's settings turn vim keys on.
func vimOn(kind agent.Kind) bool {
	home, re := os.Getenv("HOME"), vimSetting
	var files []string
	switch kind {
	case agent.KindClaude:
		files = []string{filepath.Join(envDir("CLAUDE_CONFIG_DIR", ".claude"), "settings.json"), filepath.Join(envDir("CLAUDE_CONFIG_DIR", ""), ".claude.json")}
	case agent.KindAntigravity:
		files = []string{filepath.Join(home, ".gemini", "antigravity-cli", "settings.json")}
	case agent.KindCodex:
		files, re = []string{filepath.Join(envDir("CODEX_HOME", ".codex"), "config.toml")}, codexVim
	}
	for _, f := range files {
		if data, err := os.ReadFile(f); err == nil && re.Match(data) {
			return true
		}
	}
	return false
}
