package tmux

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/charmbracelet/lipgloss"

	"github.com/Fenho/agent-monitor-go/internal/agent"
)

// Reading a CLI's prompt off its screen, to know whether the user has
// something there. Everything here fails towards "not empty".
// ponytail: string matching on CLI UI (Claude Code 2.1, Codex 0.180, agy 1.6);
// a new layout holds reports, and the orchestrator's card says so.

// cell is one character on screen, with the styling that tells placeholder
// text from typed text.
type cell struct {
	r   rune
	dim bool
	fg  string // SGR colour parameters, "" for the default
	bg  string
}

type line []cell

func (l line) String() string { return strings.TrimRight(l.raw(), " \u00a0") }

func (l line) raw() string {
	var b strings.Builder
	for _, c := range l {
		b.WriteRune(c.r)
	}
	return b.String()
}

// parseStyled turns a styled capture into lines of cells. tmux lets a style run
// on into the next line, and gives a blank row under a background no spaces: it
// gets one here, to carry the colour. Rex writes runs of spaces as "cursor
// forward".
func parseStyled(s string) []line {
	lines := []line{nil}
	var cur cell
	rs := []rune(s)
	for i := 0; i < len(rs); i++ {
		switch r := rs[i]; {
		case r == '\n':
			if last := len(lines) - 1; len(lines[last]) == 0 && cur.bg != "" {
				lines[last] = line{{r: ' ', bg: cur.bg}}
			}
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
					lines[len(lines)-1] = append(lines[len(lines)-1], cell{r: ' ', bg: cur.bg})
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
		case strings.HasPrefix(ps[i], "48:"):
			c.bg = ps[i]
		case n == 0 && !strings.Contains(ps[i], ":"):
			c.dim, c.fg, c.bg = false, "", ""
		case n == 2:
			c.dim = true
		case n == 22:
			c.dim = false
		case n == 39:
			c.fg = ""
		case (n >= 30 && n <= 37) || (n >= 90 && n <= 97):
			c.fg = ps[i]
		case n == 49:
			c.bg = ""
		case (n >= 40 && n <= 47) || (n >= 100 && n <= 107):
			c.bg = ps[i]
		case n == 38 || n == 48 || n == 58:
			skip := 0
			if i+1 < len(ps) {
				skip = map[string]int{"5": 2, "2": 4}[ps[i+1]]
			}
			colour := strings.Join(ps[i:min(len(ps), i+1+skip)], ";")
			switch n {
			case 38:
				c.fg = colour
			case 48:
				c.bg = colour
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
	shaded       bool // Codex 0.180's, which always shows a placeholder when empty
}

// border is a rule across the screen. Claude writes a session's name in it.
func border(l line) bool {
	s := l.String()
	return strings.HasPrefix(s, "─") && strings.HasSuffix(s, "─") && strings.Count(s, "─") >= 10
}

// findBox finds the input box: between the last two borders on screen, from a
// line that opens with the CLI's prompt character. Codex 0.180 shades the box
// instead when it knows the terminal's background.
func findBox(kind agent.Kind, lines []line) (inputBox, bool) {
	char, ok := promptChar[kind]
	if !ok {
		return inputBox{}, false
	}
	if kind == agent.KindCodex {
		if lines, ok = chatSide(lines); !ok {
			return inputBox{}, false
		}
	}
	bottom := len(lines) - 1
	for bottom >= 0 && !border(lines[bottom]) {
		bottom--
	}
	top := bottom - 1
	for top >= 0 && !border(lines[top]) {
		top--
	}
	// Borders with something shaded under them are of an older session.
	shaded := func(l line) bool { return shadeOf(l) != "" }
	old := kind == agent.KindCodex && slices.ContainsFunc(lines[bottom+1:], shaded)
	if !old && top >= 0 && bottom-top >= 2 && opens(lines[top+1], char) {
		return boxAt(lines, top, bottom), true
	}
	if kind == agent.KindCodex {
		return findShaded(lines, char)
	}
	return inputBox{}, false
}

// opens: l starts with the prompt character.
func opens(l line, char rune) bool {
	return len(l) > 0 && l[0].r == char && (len(l) == 1 || unicode.IsSpace(l[1].r))
}

// boxAt is the box between rows top and bottom.
func boxAt(lines []line, top, bottom int) inputBox {
	content := append([]line{lines[top+1][1:]}, lines[top+2:bottom]...)
	return inputBox{content: content, above: lines[:top], below: lines[bottom+1:]}
}

// shadeOf is the background all of l has, "" if none or several.
func shadeOf(l line) string {
	if len(l) == 0 || slices.ContainsFunc(l, func(c cell) bool { return c.bg != l[0].bg }) {
		return ""
	}
	return l[0].bg
}

// chatSide is the chat's part of a Codex screen, which is all of it unless a file
// or another panel is open beside it, behind a dim "│" down every row. It is
// false when typing would not surely go to the chat: only while the chat has the
// focus does the panel's last row offer the keys to "focus sidebar".
func chatSide(lines []line) ([]line, bool) {
	end := len(lines)
	for end > 0 && lines[end-1].String() == "" {
		end--
	}
	var bars map[int]bool // the columns with a bar in every row so far
	cuts := make([]map[int]int, end)
	for i, l := range lines[:end] {
		cuts[i] = map[int]int{} // column -> index in l
		for j, c := range l {
			if c.r == '│' && c.dim && c.bg == "" {
				if col := lipgloss.Width(l[:j].raw()); i == 0 || bars[col] {
					cuts[i][col] = j
				}
			}
		}
		bars = map[int]bool{}
		for col := range cuts[i] {
			bars[col] = true
		}
	}
	if len(bars) == 0 {
		return lines, true
	}
	if len(bars) > 1 {
		return nil, false // the chat may be in the middle
	}
	left := make([]line, end)
	for col := range bars {
		for i, l := range lines[:end] {
			left[i] = l[:cuts[i][col]]
		}
		last := lines[end-1]
		if !strings.Contains(last[cuts[end-1][col]:].String(), "focus sidebar") {
			return nil, false
		}
	}
	return left, true
}

// withoutPanel cuts the panel beside a Codex chat (see chatSide) off the plain
// end of its screen: a file there can hold the words Codex shows while it works
// or asks. The bar runs up from the last row; scrollback above it has none. If
// the chat's "›" isn't left of the bar, nothing is cut.
func withoutPanel(tail string) string {
	rows := strings.Split(strings.TrimRight(tail, "\n "), "\n")
	last := rows[len(rows)-1]
	for at, r := range last {
		if r != '│' {
			continue
		}
		col, cut, prompt := lipgloss.Width(last[:at]), slices.Clone(rows), false
		for i := len(rows) - 1; i >= 0; i-- {
			left, ok := leftOf(rows[i], col)
			if !ok {
				break
			}
			cut[i] = left
			prompt = prompt || strings.HasPrefix(left, "›")
		}
		if prompt {
			return strings.Join(cut, "\n")
		}
	}
	return tail
}

// leftOf is row up to the bar at column col, if it has one there.
func leftOf(row string, col int) (string, bool) {
	for at, r := range row {
		if r == '│' && lipgloss.Width(row[:at]) == col {
			return row[:at], true
		}
	}
	return "", false
}

// usageNotice: l is what Codex prints right above its box when usage is low, at
// the right edge: "⚠ 5h limit: 18% left · …". It takes the place of the blank row,
// and a menu takes its place. Menus and titles are indented by 2.
// ponytail: in a pane too narrow to indent it by 10, reports wait.
func usageNotice(l line) bool {
	s := l.String()
	text := strings.TrimLeft(s, " ")
	return strings.HasPrefix(text, "⚠") && len(s)-len(text) >= 10 &&
		!slices.ContainsFunc(l, func(c cell) bool { return c.bg != "" })
}

// findShaded finds a box drawn as a shaded block: a blank row, the prompt, a
// blank row, then the footer. Codex shades the messages sent before and its
// menus too. Those messages have a dim prompt character and no footer; a menu
// opens with a title, or sits on the box with no line between them.
func findShaded(lines []line, char rune) (inputBox, bool) {
	blank := func(i int) bool { return lines[i].String() == "" }
	bottom := len(lines) - 1
	for bottom >= 0 && shadeOf(lines[bottom]) == "" {
		bottom--
	}
	if bottom < 2 || !blank(bottom) {
		return inputBox{}, false
	}
	shade, first := shadeOf(lines[bottom]), bottom-1
	for first > 0 && shadeOf(lines[first]) == shade && lines[first][0].r != char {
		first--
	}
	top := first - 1
	if top < 0 || !opens(lines[first], char) || lines[first][0].dim || shadeOf(lines[first]) != shade ||
		shadeOf(lines[top]) != shade || !blank(top) || (top > 0 && !blank(top-1) && !usageNotice(lines[top-1])) {
		return inputBox{}, false
	}
	// tmux doesn't tell a shaded blank row from the unshaded one after a
	// message, so two of them may be the end of a message.
	if first < bottom-1 && blank(bottom-1) {
		return inputBox{}, false
	}
	end := bottom + 1
	for end < len(lines) && strings.HasPrefix(lines[end].String(), "  ") {
		end++
	}
	for i := end; i < len(lines); i++ {
		if !blank(i) {
			return inputBox{}, false
		}
	}
	b := boxAt(lines, top, bottom)
	b.shaded = true
	return b, true
}

// menu: a list with a cursor is open next to the box, and Enter would pick from
// it. agy opens it below; Claude and Codex right above, where Claude indents
// the cursor and Codex leaves no blank line, unlike the messages sent before.
func (b inputBox) menu() bool {
	cursor := func(l line) bool {
		t := strings.TrimSpace(l.String())
		return strings.HasPrefix(t, "❯ ") || strings.HasPrefix(t, "› ") || strings.HasPrefix(t, "> ")
	}
	search := func(l line) bool { return strings.Contains(l.String(), "reverse-i-search:") } // Codex's ctrl+r
	if slices.ContainsFunc(b.below, cursor) || slices.ContainsFunc(b.below, search) {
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
	// No placeholder: spaces, or a draft whose text is scrolled out of sight.
	if b.menu() || (b.shaded && b.text() == "") {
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
