package setup

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"strings"
)

type object = map[string]any

func jsonEdit(change func(object) error) edit {
	return func(old string) (string, error) {
		root := object{}
		if old != "" {
			dec := json.NewDecoder(strings.NewReader(old))
			dec.UseNumber()
			if !json.Valid([]byte(old)) || dec.Decode(&root) != nil || root == nil {
				return "", errors.New("expected a JSON object")
			}
		}
		before, _ := json.Marshal(root)
		if err := change(root); err != nil {
			return "", err
		}
		after, err := json.Marshal(root)
		if err != nil {
			return "", err
		}
		if string(before) == string(after) {
			return old, nil
		}
		data, err := json.MarshalIndent(root, "", "  ")
		return string(data) + "\n", err
	}
}

func section(root object, key string) (object, error) {
	if _, ok := root[key]; !ok {
		root[key] = object{}
	}
	obj, ok := root[key].(object)
	if !ok {
		return nil, fmt.Errorf("expected object at %s", key)
	}
	return obj, nil
}

var hookCommand = regexp.MustCompile(`^(?:exec\s+)?(?:"[^"]*/|'[^']*/|[^\s"']*/)?agent-monitor["']?\s+hook(?:\s+[a-zA-Z0-9_-]+)*$`)

// Remove only monitor commands, including those sharing a matcher with other tools.
func cleanHooks(entries any) ([]any, error) {
	list, ok := entries.([]any)
	if !ok {
		return nil, errors.New("expected hook array")
	}
	keep := []any{}
	for _, item := range list {
		obj, ok := item.(object)
		if !ok {
			return nil, errors.New("expected hook object")
		}
		if cmd, _ := obj["command"].(string); hookCommand.MatchString(strings.TrimSpace(cmd)) {
			continue
		}
		if nested, ok := obj["hooks"]; ok {
			children, err := cleanHooks(nested)
			if err != nil {
				return nil, err
			}
			if len(children) == 0 && len(nested.([]any)) > 0 {
				continue
			}
			obj["hooks"] = children
		}
		keep = append(keep, obj)
	}
	return keep, nil
}

var events = map[string]map[string]string{
	"claude": {"UserPromptSubmit": "", "PreToolUse": "AskUserQuestion", "PostToolUse": "*", "Notification": "permission_prompt|elicitation_dialog", "Stop": ""},
	"codex":  {"SessionStart": "", "UserPromptSubmit": "", "PreToolUse": "", "PermissionRequest": "", "PostToolUse": "", "Stop": "", "Interrupt": "", "SessionEnd": ""},
	"agy":    {"PreInvocation": "", "PreToolUse": "ask_question|ask_user_question", "PostToolUse": "ask_question|ask_user_question", "Stop": ""},
}

const cacheLines = `mkdir -p ~/.cache/agent-usage/claude-sessions
case "$sid" in ""|*[!a-zA-Z0-9_-]*) ;; *) printf '%s' "$input" > ~/.cache/agent-usage/claude-sessions/"$sid".json ;; esac`
const statusLine = `input=$(cat)
sid=$(printf '%s' "$input" | jq -r '.session_id // empty')
` + cacheLines + `
printf '%s' "$input" | jq -r '.model.display_name + (if .effort.level then " · " + .effort.level else "" end)'`

func (s *installer) hooks(cli string) edit {
	return jsonEdit(func(root object) error {
		key := "hooks"
		cmd := s.bin + " hook"
		if cli == "codex" {
			cmd += " codex"
		}
		if cli == "agy" {
			key = "agent-monitor"
		}
		dest, err := section(root, key)
		if err != nil {
			return err
		}
		groups := []object{dest}
		if cli == "agy" {
			for k, v := range root {
				if group, ok := v.(object); ok && k != key {
					groups = append(groups, group)
				}
			}
		}
		for _, group := range groups {
			for event, entries := range group {
				if _, ok := events[cli][event]; !ok {
					continue
				}
				cleaned, err := cleanHooks(entries)
				if err != nil {
					return fmt.Errorf("%s: %w", event, err)
				}
				group[event] = cleaned
			}
		}
		for event, matcher := range events[cli] {
			action := object{"type": "command", "command": cmd}
			if cli == "agy" {
				action["timeout"] = 5
			}
			entry := object{"hooks": []any{action}}
			if matcher != "" {
				entry["matcher"] = matcher
			} else if cli == "agy" {
				entry = action
			}
			entries, _ := dest[event].([]any)
			dest[event] = append(entries, entry)
		}
		if cli == "claude" {
			line := object{"type": "command", "command": statusLine}
			if existing, ok := root["statusLine"]; !ok {
				root["statusLine"] = line
			} else if !reflect.DeepEqual(existing, line) {
				fmt.Fprintf(s.out, "%s\n", "Keeping the Claude status line. With input and sid set, add these lines if missing:\n"+cacheLines)
			}
		}
		return nil
	})
}
