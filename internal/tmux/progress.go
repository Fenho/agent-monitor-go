package tmux

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Fenho/agent-monitor-go/internal/agent"
)

const progressOption = "@agent-monitor-project"

func progressOptions() (map[string]string, map[string]string, error) {
	out, err := tmuxOut("list-sessions", "-F", "#{session_id}\t#{"+progressOption+"}\t#{session_name}!")
	if err != nil {
		return nil, nil, err
	}
	live := map[string]string{}
	targets := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		target, rest, _ := strings.Cut(strings.TrimSuffix(line, "!"), "\t")
		id, name, _ := strings.Cut(rest, "\t")
		targets[name] = target
		live[name] = id
	}
	return live, targets, nil
}

func Origin() string {
	if id := mux.current(); id != "" {
		key, _, _ := mux.sessionOf(id)
		return key
	}
	return ""
}

// ProgressNotes reads one board snapshot or edits the caller's single project.
func ProgressNotes(root, stateDir string, projects []agent.Project, args []string) (map[string]agent.Progress, error) {
	result := map[string]agent.Progress{}
	err := agent.WithProgress(root, func(b *agent.Book) error {
		var live, targets map[string]string
		if Backend() == "tmux" {
			var err error
			live, targets, err = progressOptions()
			if err != nil {
				return err
			}
		}
		for _, q := range projects {
			rex := q.SessionKey
			if live != nil {
				if _, ok := live[q.Session]; !ok {
					if len(args) == 0 {
						continue
					}
					return fmt.Errorf("session disappeared")
				}
				rex = ""
			}
			id := b.Resolve(q.Session, rex, live)
			p := b.Notes[id]
			dirty := id != "" && p.Name != q.Session
			p.Name, p.RexID = q.Session, rex
			if p.Waiting == "me" {
				for _, a := range q.Agents {
					if a.Background {
						continue
					}
					if info, err := os.Stat(turnPath(stateDir, a.PaneID)); err == nil && info.ModTime().After(p.Asked) {
						p.Waiting = ""
						p.Asked = time.Time{}
						dirty = true
						break
					}
				}
			}
			if len(args) > 0 {
				if err := p.Edit(args, time.Now()); err != nil {
					return err
				}
				dirty = true
			}
			if dirty {
				var err error
				id, err = b.Save(id, p)
				if err != nil {
					return err
				}
			}
			if live != nil && id != "" && live[q.Session] != id {
				if _, err := tmuxOut("set-option", "-t", targets[q.Session], progressOption, id); err != nil {
					return err
				}
				live[q.Session] = id
			}
			result[q.SessionKey] = p
		}
		return nil
	})
	return result, err
}

func turnPath(dir, pane string) string {
	return filepath.Join(dir, "turn-"+strings.TrimPrefix(pane, "%"))
}

func Progress(scorecard, stateDir, pane string, args []string) (string, error) {
	if pane == "" {
		return "", errNoPane("progress")
	}
	key, name, err := mux.sessionOf(pane)
	if err != nil {
		return "", err
	}
	if key == "" {
		return "", fmt.Errorf("no session for pane")
	}
	ids, err := mux.sessionPanes(key)
	if err != nil {
		return "", err
	}
	q := agent.Project{SessionKey: key, Session: name}
	for _, id := range ids {
		q.Agents = append(q.Agents, agent.Agent{PaneID: id})
	}
	notes, err := ProgressNotes(filepath.Dir(scorecard), stateDir, []agent.Project{q}, args)
	if err != nil {
		return "", err
	}
	var out strings.Builder
	out.WriteString(notes[key].Summary())
	for _, r := range agent.AcceptedWork(scorecard)[name] {
		fmt.Fprintf(&out, "\nAccepted %s: %s", r.At.Format("2006-01-02 15:04"), r.What)
	}
	return out.String(), nil
}

func moveProgress(root, name, key string, preflight bool) error {
	return agent.WithProgress(root, func(b *agent.Book) error {
		if len(b.Notes) == 0 {
			return nil
		}
		live, _, err := progressOptions()
		if err != nil {
			return err
		}
		id := b.Resolve(name, "", live)
		if id == "" {
			return nil
		}
		if key != "" && b.Resolve(name, key, nil) != "" {
			return fmt.Errorf("destination already has progress notes")
		}
		if preflight {
			return nil
		}
		p := b.Notes[id]
		p.Name, p.RexID = name, key
		_, err = b.Save(id, p)
		return err
	})
}
