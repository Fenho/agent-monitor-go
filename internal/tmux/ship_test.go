package tmux

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Fenho/agent-monitor-go/internal/agent"
	"github.com/Fenho/agent-monitor-go/internal/state"
)

const fakeStart = "Mon Jan  5 12:00:00 2026"

func TestClosePlanner(t *testing.T) {
	for _, tc := range []string{
		"not orchestrator", "missing prefix", "builder name", "wrong type", "not done",
		"draft", "unlaunched", "wrong launch", "example", "conflicting status",
		"missing builder", "no builder record", "builder is planner", "wrong task",
		"working", "waiting", "no agent", "slash", "dot dot", "leading dot", "accepted",
	} {
		t.Run(tc, func(t *testing.T) {
			f := newFake(t)
			root, states := t.TempDir(), t.TempDir()
			t.Setenv("HOME", root)
			data := filepath.Join(root, "backend")
			reports := agent.ReportsDir(data)
			card := filepath.Join(root, "scorecard.md")
			checkout := root
			if tc == "accepted" {
				// A merged sibling worktree would be eligible for cleanup.
				checkout = newRig(t).wt
			}
			dir := filepath.Join(checkout, "plans")
			if err := os.Mkdir(dir, 0700); err != nil {
				t.Fatal(err)
			}
			task, caller := "foo", "%1"
			planner := agent.Report{Task: "plan-foo", Type: "plan", Status: agent.StatusDone, Dir: checkout}
			builder := agent.Report{Task: "foo", Type: "bug"}
			plan := "Status: approved\nLaunched: foo 2026-01-05\n"
			id, bid, cmd, tail := "%2", "%3", "codex", ""
			switch tc {
			case "not orchestrator":
				caller = "%3"
			case "missing prefix":
				id = ""
			case "builder name":
				task = "other"
			case "wrong type":
				planner.Type = "bug"
			case "not done":
				planner.Status = agent.StatusBlocked
			case "draft":
				plan = "Status: draft\nLaunched: foo 2026-01-05"
			case "unlaunched":
				plan = "Status: approved"
			case "example":
				plan = "Status: approved\n```text\nLaunched: foo 2026-01-05\n```"
			case "conflicting status":
				plan = "Status: draft\n" + plan
			case "wrong launch":
				plan = "Status: approved\nLaunched: foo-bar 2026-01-05"
			case "missing builder":
				bid = ""
			case "builder is planner":
				builder.Type = "plan"
			case "wrong task":
				planner.Task = "plan-other"
			case "working":
				if err := state.Write(states, "2", state.Thinking, time.Now()); err != nil {
					t.Fatal(err)
				}
			case "waiting":
				tail = "Would you like to run the following command?"
			case "no agent":
				cmd = "sh"
			case "slash":
				task = "a/b"
			case "dot dot":
				task = "a..b"
			case "leading dot":
				task = ".foo"
			}
			write(t, filepath.Join(dir, "foo.md"), plan)
			if err := agent.WriteStages(filepath.Join(data, "stages"), map[string]agent.Role{"%1": agent.Orchestrator}); err != nil {
				t.Fatal(err)
			}
			if err := agent.WriteReport(reports, "2", planner); err != nil {
				t.Fatal(err)
			}
			if tc != "no builder record" {
				if err := agent.WriteReport(reports, "3", builder); err != nil {
					t.Fatal(err)
				}
			}
			journal := filepath.Join(data, "stage-events")
			write(t, journal, "1 %2 worker\n2 %3 worker\n")
			f.on("tmux", "display-message", "proj", "list-panes -t =proj:=plan-foo", id, "list-panes -t =proj:=foo", bid,
				"list-panes -t =proj:=other", "%3",
				"list-panes -a", "%2\\t100\\tproj\\t1\\tplan-foo\\tsh\\t"+root+"\\t0\\ttitle\\t0\\t0\\n", "capture-pane", tail)
			f.on("ps", "-axo", "100 1 "+cmd+"\\n", "-o lstart=", fakeStart)
			read := func(path string) string {
				b, err := os.ReadFile(path)
				if os.IsNotExist(err) {
					return "<missing>"
				}
				if err != nil {
					t.Fatal(err)
				}
				return string(b)
			}
			p, b := filepath.Join(reports, "2"), filepath.Join(reports, "3")
			beforeP, beforeB, beforeJ := read(p), read(b), read(journal)
			out, err := ClosePlanner(data, states, card, caller, task)
			var closed []string
			scans := 0
			for _, call := range f.calls("tmux") {
				if call[0] == "list-panes" && call[1] == "-a" {
					scans++
				}
				if call[0] == "kill-pane" {
					closed = append(closed, strings.Join(call, " "))
				}
			}
			if read(b) != beforeB {
				t.Fatal("builder record changed")
			}
			if tc != "accepted" {
				if err == nil || len(closed) != 0 || exists(card) || exists(filepath.Join(data, "scorecard.md")) || read(p) != beforeP || read(journal) != beforeJ {
					t.Fatalf("refusal: %q %v closed %v", out, err, closed)
				}
				return
			}
			if scans != 1 || !exists(checkout) || err != nil || out != "closed plan-foo (accepted)" || strings.Join(closed, ",") != "kill-pane -t %2" || exists(p) || read(journal) != "2 %3 worker\n" || strings.Count(read(card), "| accepted |") != 1 || !strings.Contains(read(card), "plan-foo") || exists(filepath.Join(data, "scorecard.md")) {
				t.Fatalf("%q %v closed %v card %s", out, err, closed, read(card))
			}
		})
	}
}

func TestShipFailure(t *testing.T) {
	for _, step := range []string{"agent start time", "writing scorecard", "closing pane", "pruning journal", "removing report"} {
		t.Run(step, func(t *testing.T) {
			f := newFake(t)
			data := t.TempDir()
			card := filepath.Join(data, "scorecard.md")
			f.on("ps", "-o lstart=", fakeStart)
			switch step {
			case "agent start time":
				f.on("ps", "-o", "!fail")
			case "writing scorecard":
				card = data
			case "closing pane":
				f.on("tmux", "kill-pane", "!fail")
			case "pruning journal":
				journal := filepath.Join(data, "stage-events")
				if err := os.WriteFile(journal, []byte("1 %2 worker\n"), 0400); err != nil {
					t.Fatal(err)
				}
			case "removing report":
				dir := filepath.Join(agent.ReportsDir(data), "2")
				if err := os.MkdirAll(dir, 0700); err != nil {
					t.Fatal(err)
				}
				write(t, filepath.Join(dir, "file"), "keep")
			}
			_, err := Ship(data, card, agent.Agent{PaneID: "%2", AgentPID: "100"}, agent.Accepted)
			if err == nil || !strings.Contains(err.Error(), step) {
				t.Fatalf("got %v", err)
			}
		})
	}
}
