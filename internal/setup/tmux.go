package setup

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

func (s *installer) tmux(home string) {
	path := filepath.Join(home, ".tmux.conf")
	if _, err := os.Stat(path); os.IsNotExist(err) {
		alt := filepath.Join(filepath.Dir(configDir()), "tmux/tmux.conf")
		if _, err := os.Stat(alt); err == nil {
			path = alt
		}
	}
	_, err := os.Stat(filepath.Join(home, ".tmux/plugins/tmux-resurrect"))
	before := s.changes
	s.file(path, func(old string) (string, error) {
		next, err := tmuxConfig(old, s.bin, err == nil)
		if err != nil || next == old {
			return next, err
		}
		// Parse without running the user's commands or connecting to their server.
		dir, err := os.MkdirTemp("", "am")
		if err != nil {
			return "", err
		}
		defer os.RemoveAll(dir)
		cmd := exec.Command("tmux", "-S", filepath.Join(dir, "s"), "-f", "/dev/null", "start-server", ";", "source-file", "-n", "-")
		cmd.Stdin = strings.NewReader(next)
		if msg, e := cmd.CombinedOutput(); e != nil {
			return "", fmt.Errorf("tmux parse: %w %s", e, msg)
		}
		return next, nil
	})
	if !s.yes && !s.dry && s.changes == before {
		return
	}
	for _, args := range [][]string{{"source-file", path}, {"run-shell", "-b", s.bin + " watch"}} {
		desc := fmt.Sprintf("tmux %s %q", strings.Join(args[:len(args)-1], " "), args[len(args)-1])
		if s.yes || s.dry {
			fmt.Fprintln(s.out, "Run in tmux if needed:", desc)
			continue
		}
		if s.approve(desc) {
			if msg, e := exec.Command("tmux", args...).CombinedOutput(); e != nil {
				s.skip(desc, fmt.Errorf("%w %s", e, msg))
			}
		}
	}
}

func tmuxConfig(old, bin string, resurrect bool) (string, error) {
	const start = "# >>> agent-monitor >>>"
	const end = "# <<< agent-monitor <<<"
	if strings.ContainsRune(old, 0) {
		return "", fmt.Errorf("invalid tmux file")
	}
	if strings.Contains(old, start) || strings.Contains(old, end) {
		_, e := marked(old, "", start, end)
		if e != nil {
			return "", e
		}
		i := strings.Index(old, start)
		block := old[i:strings.Index(old, end)]
		var prior string
		for _, row := range strings.Split(block, "\n") {
			if strings.HasPrefix(row, "bind") {
				prior = row + "\n"
			}
		}
		old = old[:i] + prior + strings.TrimPrefix(old[strings.Index(old, end)+len(end):], "\n")
	}
	popup := "bind a display-popup -E -w 90% -h 80% " + bin
	monitor := regexp.MustCompile(`(?:^|[\s"'])(?:[^\s"']*/)?agent-monitor["']?\s+(watch|seen|save|restore)\b`)
	binding := regexp.MustCompile(`^bind(?:-key)?\s+(?:(?:-T\s+prefix|-r)\s+)*["']?a["']?\s`)
	executable := regexp.MustCompile(`(?:[^\s"']*/)?agent-monitor$`)
	var keep []string
	pos := -1
	for _, line := range strings.SplitAfter(old, "\n") {
		t := strings.TrimSpace(line)
		if t == "" || strings.HasPrefix(t, "#") {
			keep = append(keep, line)
			continue
		}
		if binding.MatchString(t) {
			if !strings.Contains(t, "display-popup") || !executable.MatchString(t) {
				popup = ""
			} else {
				popup = executable.ReplaceAllString(t, bin)
				continue
			}
		}
		if m := monitor.FindStringSubmatch(t); m != nil {
			op := strings.Fields(t)[0]
			switch m[1] {
			case "watch":
				if op != "run" && op != "run-shell" {
					keep = append(keep, line)
					continue
				}
			case "seen":
				if op != "set-hook" {
					keep = append(keep, line)
					continue
				}
			default:
				if !strings.Contains(t, "@resurrect-hook-post-"+m[1]+"-all") {
					keep = append(keep, line)
					continue
				}
			}
			if strings.Contains(t, ";") || strings.Contains(t, " # ") {
				return "", fmt.Errorf("check compound command %q manually", t)
			}
			if m[1] == "watch" || m[1] == "seen" || resurrect {
				continue
			}
		}
		if strings.HasPrefix(t, "run") && strings.Contains(t, "tpm/tpm") && pos < 0 {
			pos = len(keep)
		}
		keep = append(keep, line)
	}
	lines := []string{start}
	if popup != "" {
		lines = append(lines, popup)
	}
	lines = append(lines, "run-shell -b '"+bin+" watch'")
	for _, hook := range []string{"after-select-pane", "after-select-window", "client-session-changed"} {
		index := 900
		for strings.Contains(old, fmt.Sprintf("%s[%d]", hook, index)) {
			index++
		}
		lines = append(lines, fmt.Sprintf("set-hook -g %s[%d] 'run-shell -b \"%s seen #{pane_id}\"'", hook, index, bin))
	}
	if resurrect {
		for _, action := range []string{"save", "restore"} {
			key := "@resurrect-hook-post-" + action + "-all"
			if !strings.Contains(strings.Join(keep, ""), key) {
				lines = append(lines, "set -g "+key+" '"+bin+" "+action+"'")
			}
		}
	}
	lines = append(lines, end, "")
	if pos < 0 {
		pos = len(keep)
	}
	return appendBlock(strings.Join(keep[:pos], ""), strings.Join(lines, "\n")) + strings.Join(keep[pos:], ""), nil
}
