package agent

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

type Milestone struct {
	Text, Evidence string
	Done           time.Time
}
type Progress struct {
	Name, RexID         string
	Goal, Next, Waiting string
	Updated, Asked      time.Time
	Suggested           bool
	Milestones          []Milestone
}

// Line is the terminal boundary for both agent input and on-disk text.
func Line(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return ' '
		}
		if !unicode.IsPrint(r) {
			return -1
		}
		return r
	}, s)
	runes := []rune(strings.Join(strings.Fields(s), " "))
	return string(runes[:min(len(runes), 240)])
}

func (p *Progress) Edit(args []string, now time.Time) error {
	usage := fmt.Errorf("usage: progress goal|next <text> | waiting me|agent|other: who|none | milestone add <text>|rename N <text>|done N <evidence>|undo N|remove N | suggested on|off")
	if len(args) < 2 {
		return usage
	}
	val := Line(strings.Join(args[1:], " "))
	if val == "" {
		return usage
	}
	switch args[0] {
	case "goal":
		p.Goal = val
	case "next":
		p.Next = val
	case "suggested":
		if val != "on" && val != "off" {
			return usage
		}
		p.Suggested = val == "on"
	case "waiting":
		if val != "me" && val != "agent" && val != "none" && !strings.HasPrefix(val, "other: ") {
			return usage
		}
		p.Waiting = val
		p.Asked = time.Time{}
		if val == "me" {
			p.Asked = now
		}
		if val == "none" {
			p.Waiting = ""
		}
	case "milestone":
		if len(args) < 3 {
			return usage
		}
		if args[1] == "add" {
			text := Line(strings.Join(args[2:], " "))
			if text == "" {
				return usage
			}
			p.Milestones = append(p.Milestones, Milestone{Text: text})
			break
		}
		n, err := strconv.Atoi(args[2])
		if err != nil || n < 1 || n > len(p.Milestones) {
			return usage
		}
		m := &p.Milestones[n-1]
		switch args[1] {
		case "rename":
			text := Line(strings.Join(args[3:], " "))
			if text == "" {
				return usage
			}
			m.Text = text
		case "done":
			evidence := Line(strings.Join(args[3:], " "))
			if evidence == "" {
				return usage
			}
			m.Done, m.Evidence = now, evidence
		case "undo", "remove":
			if len(args) != 3 {
				return usage
			}
			if args[1] == "undo" {
				m.Done, m.Evidence = time.Time{}, ""
			} else {
				p.Milestones = slices.Delete(p.Milestones, n-1, n)
			}
		default:
			return usage
		}
	default:
		return usage
	}
	p.Updated = now
	return nil
}

// Book is used only within WithProgress. The lock covers identity resolution
// (including reading live tmux options) as well as the read-modify-write.
type Book struct {
	dir   string
	Notes map[string]Progress
}

func WithProgress(root string, fn func(*Book) error) error {
	dir := filepath.Join(root, "progress")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	if err := os.Chmod(dir, 0700); err != nil {
		return err
	}
	unlock, err := lockReports(dir)
	if err != nil {
		return err
	}
	defer unlock()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	b := &Book{dir: dir, Notes: map[string]Progress{}}
	for _, e := range entries {
		id, ok := strings.CutSuffix(e.Name(), ".json")
		if !ok || len(id) != 32 || !e.Type().IsRegular() {
			continue
		}
		if _, err := hex.DecodeString(id); err != nil {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		var p Progress
		if err == nil && json.Unmarshal(data, &p) == nil && p.Name != "" {
			b.Notes[id] = p
		}
	}
	return fn(b)
}

func (b *Book) Save(id string, p Progress) (string, error) {
	if _, ok := b.Notes[id]; !ok {
		var raw [16]byte
		rand.Read(raw[:])
		id = hex.EncodeToString(raw[:])
	}
	data, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return "", err
	}
	f, err := os.CreateTemp(b.dir, ".note-")
	if err != nil {
		return "", err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	closeErr := f.Close()
	if err != nil {
		return "", err
	}
	if closeErr != nil {
		return "", closeErr
	}
	if err = os.Rename(f.Name(), filepath.Join(b.dir, id+".json")); err != nil {
		return "", err
	}
	b.Notes[id] = p
	return id, nil
}

// Resolve never lends a renamed session's file to a new holder of its name.
// A Rex binding permanently retires the old tmux option after a move.
func (b *Book) Resolve(name, rexID string, live map[string]string) string {
	if rexID == "" && live[name] != "" {
		id := live[name]
		for k, v := range live {
			if k != name && v == id {
				return ""
			}
		}
		if p, ok := b.Notes[id]; ok && p.RexID == "" {
			return id
		}
		return ""
	}
	var found string
	for id, p := range b.Notes {
		if p.RexID != rexID {
			continue
		}
		if rexID == "" {
			if p.Name != name {
				continue
			}
			held := false
			for _, v := range live {
				if v == id {
					held = true
					break
				}
			}
			if held {
				continue
			}
		}
		if found != "" {
			return ""
		}
		found = id
	}
	return found
}

type Finish struct {
	At   time.Time
	What string
}

// AcceptedWork reads the stable scorecard columns. Plan approvals and
// rejected work do not represent deliveries.
func AcceptedWork(path string) map[string][]Finish {
	out := map[string][]Finish{}
	data, _ := os.ReadFile(path)
	for _, line := range strings.Split(string(data), "\n") {
		cells := strings.Split(line, " | ")
		if len(cells) < 10 || cells[9] != Accepted || cells[3] == "plan" {
			continue
		}
		at, err := time.ParseInLocation("2006-01-02 15:04", strings.TrimPrefix(cells[0], "| "), time.Local)
		if err != nil {
			continue
		}
		name := strings.ReplaceAll(cells[1], `\|`, "|")
		out[name] = append(out[name], Finish{at, Line(strings.ReplaceAll(cells[2], `\|`, "|"))})
	}
	for _, rows := range out {
		slices.SortStableFunc(rows, func(a, b Finish) int { return a.At.Compare(b.At) })
	}
	return out
}

func (p Progress) Summary() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s  Goal: %s\n", Line(p.Name), Line(p.Goal))
	done := 0
	for i, m := range p.Milestones {
		status := "open"
		if !m.Done.IsZero() {
			done++
			status = m.Done.Format(time.DateOnly) + " " + Line(m.Evidence)
		}
		fmt.Fprintf(&b, "%d. %s [%s]\n", i+1, Line(m.Text), status)
	}
	if len(p.Milestones) > 0 {
		fmt.Fprintf(&b, "%d of %d\n", done, len(p.Milestones))
	}
	fmt.Fprintf(&b, "Next: %s  Waiting: %s  Suggested: %t", Line(p.Next), Line(p.Waiting), p.Suggested)
	if !p.Updated.IsZero() {
		fmt.Fprintf(&b, "  Updated: %s", p.Updated.Format(time.RFC3339))
	}
	return b.String()
}
