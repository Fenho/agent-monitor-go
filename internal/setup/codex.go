package setup

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

// Preserve comments, layout and unrelated fields. Reparse and compare the whole
// document before accepting a textual edit (including dotted and multiline keys).
func title(old string) (string, error) {
	var root object
	if err := toml.Unmarshal([]byte(old), &root); err != nil {
		return "", err
	}
	if root == nil {
		root = object{}
	}
	_, hasTable := root["tui"]
	tui, err := section(root, "tui")
	if err != nil {
		return "", err
	}
	values := []any{"thread-id", "thread-name", "project-name"}
	prior, found := tui["terminal_title"]
	if found {
		list, ok := prior.([]any)
		if !ok {
			return "", errors.New("terminal_title must be an array")
		}
		if len(list) > 0 && list[0] == "thread-id" {
			return old, nil
		}
		if len(list) > 0 {
			values = values[:1]
			for _, item := range list {
				if _, ok := item.(string); !ok {
					return "", errors.New("expected string title components")
				}
				if item != "thread-id" {
					values = append(values, item)
				}
			}
		}
	}
	tui["terminal_title"] = values
	data, _ := json.Marshal(values)
	line := "terminal_title = " + string(data) + "\n"
	valid := func(next string) bool {
		var parsed object
		return toml.Unmarshal([]byte(next), &parsed) == nil && reflect.DeepEqual(parsed, root)
	}
	if !hasTable {
		next := appendBlock(old, "[tui]\n"+line)
		if valid(next) {
			return next, nil
		}
	}
	if !found {
		for _, i := range regexp.MustCompile(`(?m)^\s*\[\s*["']?tui["']?\s*\][^\n]*(?:\n|$)`).FindAllStringIndex(old, -1) {
			next := appendBlock(old[:i[1]], line) + old[i[1]:]
			if valid(next) {
				return next, nil
			}
		}
		next := "tui." + line + old
		if valid(next) {
			return next, nil
		}
	} else {
		for _, i := range regexp.MustCompile(`\bterminal_title["']?\s*=\s*\[`).FindAllStringIndex(old, -1) {
			for j := i[1]; j < len(old); j++ {
				if old[j] != ']' {
					continue
				}
				next := old[:i[1]-1] + string(data) + old[j+1:]
				if valid(next) {
					return next, nil
				}
			}
		}
	}
	return "", errors.New("could not safely edit tui.terminal_title")
}

func appendBlock(old, block string) string {
	if old != "" && !strings.HasSuffix(old, "\n") {
		old += "\n"
	}
	return old + block
}

func commands(bin, ask string) [][]string {
	list := [][]string{{ask}}
	for _, exe := range []string{"agent-monitor", bin} {
		for _, sub := range []string{"role", "usage", "project", "progress", "report", "dispatch", "handoff"} {
			list = append(list, []string{exe, sub})
		}
	}
	return list
}

func agyRules(cmds [][]string) edit {
	return jsonEdit(func(root object) error {
		perms, err := section(root, "permissions")
		if err != nil {
			return err
		}
		list, ok := perms["allow"].([]any)
		if _, exists := perms["allow"]; exists && !ok {
			return errors.New("expected permissions.allow array")
		}
		for _, cmd := range cmds {
			rule := "command(" + strings.Join(cmd, " ") + ")"
			if !slices.Contains(list, any(rule)) && !slices.Contains(list, any("command("+cmd[0]+")")) {
				list = append(list, rule)
			}
		}
		perms["allow"] = list
		return nil
	})
}

// Match both a broad executable prefix and lists of allowed subcommands.
func covered(pattern []any, cmd []string) bool {
	if len(pattern) == 0 || len(pattern) > len(cmd) {
		return false
	}
	for i, v := range pattern {
		if alternatives, ok := v.([]any); ok {
			if !slices.Contains(alternatives, any(cmd[i])) {
				return false
			}
		} else if v != cmd[i] {
			return false
		}
	}
	return true
}

func codexRules(dir string, cmds [][]string) edit {
	return func(old string) (string, error) {
		files, err := filepath.Glob(filepath.Join(dir, "*.rules"))
		if err != nil {
			return "", err
		}
		var patterns [][]any
		rule := regexp.MustCompile(`(?s)prefix_rule\s*\(\s*pattern\s*=\s*(\[[^()]*?\])\s*,\s*decision\s*=\s*["']allow["']\s*,?\s*\)`)
		for _, file := range files {
			data, err := os.ReadFile(file)
			if err != nil {
				return "", err
			}
			clean := regexp.MustCompile(`(?m)^\s*#.*$`).ReplaceAllString(string(data), "")
			matches := rule.FindAllStringSubmatch(clean, -1)
			if filepath.Base(file) == "agent-monitor.rules" && strings.TrimSpace(rule.ReplaceAllString(clean, "")) != "" {
				return "", errors.New("unrecognized rules file")
			}
			for _, match := range matches {
				var p []any
				if json.Unmarshal([]byte(strings.ReplaceAll(match[1], "'", "\"")), &p) == nil {
					patterns = append(patterns, p)
				} else if filepath.Base(file) == "agent-monitor.rules" {
					return "", errors.New("invalid command pattern")
				}
			}
		}
		var lines strings.Builder
		for _, cmd := range cmds {
			if slices.ContainsFunc(patterns, func(p []any) bool { return covered(p, cmd) }) {
				continue
			}
			pattern, _ := json.Marshal(cmd)
			fmt.Fprintf(&lines, "prefix_rule(pattern=%s, decision=\"allow\")\n", pattern)
		}
		if lines.Len() == 0 {
			return old, nil
		}
		return appendBlock(old, lines.String()), nil
	}
}
