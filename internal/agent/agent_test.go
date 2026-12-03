package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestStageStepClamps(t *testing.T) {
	if got := Executing.Step(1); got != Reviewing {
		t.Errorf("Executing+1 = %v", got)
	}
	if got := Reviewing.Step(1); got != Reviewing {
		t.Errorf("Reviewing+1 = %v", got)
	}
	if got := Executing.Step(-1); got != Planning {
		t.Errorf("Executing-1 = %v", got)
	}
	if got := Planning.Step(-1); got != Planning {
		t.Errorf("Planning-1 = %v", got)
	}
}

func TestStagesRoundTripAndPrune(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "stages")
	live := []Project{{Agents: []Agent{{PaneID: "%1"}, {PaneID: "%2"}}}}
	in := map[string]Stage{"%1": Reviewing, "%2": Standing, "%9": Reviewing}
	if err := SaveStages(path, in, live); err != nil {
		t.Fatal(err)
	}
	got := LoadStages(path)
	if len(got) != 2 || got["%1"] != Reviewing || got["%2"] != Standing {
		t.Fatalf("got %v", got) // %9 is not live, so it must be pruned
	}
}

func TestStageTimesAndHistory(t *testing.T) {
	dir := t.TempDir()
	journal := filepath.Join(dir, "stage-events")
	t0 := time.Unix(1_000_000, 0)
	at := func(min int) time.Time { return t0.Add(time.Duration(min) * time.Minute) }

	_ = LogStage(journal, "%1", Planning, at(5))
	_ = LogStage(journal, "%2", Reviewing, at(6)) // other pane: ignored
	_ = LogStage(journal, "%1", Executing, at(20))
	_ = LogStage(journal, "%1", Reviewing, at(80))

	got := StageTimes(journal, "%1", t0, at(95))
	want := map[Stage]time.Duration{Executing: 65 * time.Minute, Planning: 15 * time.Minute, Reviewing: 15 * time.Minute}
	for s, d := range want {
		if got[s] != d {
			t.Errorf("%v = %v, want %v", s, got[s], d)
		}
	}

	if err := ForgetPane(journal, "%1"); err != nil {
		t.Fatal(err)
	}
	if got := StageTimes(journal, "%1", t0, at(10)); got[Executing] != 10*time.Minute || len(got) != 1 {
		t.Errorf("after forget: %v", got)
	}

	hist := filepath.Join(dir, "history.md")
	a := Agent{Session: "6 privanza", Title: "Fix | tooltip", Branch: "main"}
	_ = AppendHistory(hist, a, at(95), want)
	_ = AppendHistory(hist, a, at(95), want)
	data, _ := os.ReadFile(hist)
	s := string(data)
	if strings.Count(s, "| Shipped |") != 1 || strings.Count(s, "| 15m | 1h05m | 15m | 1h35m |") != 2 || !strings.Contains(s, `Fix \| tooltip`) {
		t.Errorf("history:\n%s", s)
	}
}

func TestRemapKeepsTimeAcrossRestore(t *testing.T) {
	dir := t.TempDir()
	stages, journal := filepath.Join(dir, "stages"), filepath.Join(dir, "stage-events")
	t0 := time.Unix(1_000_000, 0)
	at := func(min int) time.Time { return t0.Add(time.Duration(min) * time.Minute) }

	// before the crash: %5 started at t0, went to REVIEWING at 30m; %7 is unrelated
	_ = LogStage(journal, "%5", Reviewing, at(30))
	_ = LogStage(journal, "%7", Planning, at(1))
	_ = SaveStages(stages, map[string]Stage{"%5": Reviewing, "%7": Planning},
		[]Project{{Agents: []Agent{{PaneID: "%5"}, {PaneID: "%7"}}}})

	// restore: %5 came back as %2 (saved start t0); %7 wasn't saved
	if err := RemapPanes(stages, journal, map[string]string{"%5": "%2"}); err != nil {
		t.Fatal(err)
	}
	_ = LogStage(journal, "%2", Executing, t0) // restore records the original start

	if got := LoadStages(stages); len(got) != 1 || got["%2"] != Reviewing {
		t.Fatalf("stages = %v", got)
	}
	// the resumed process started at 60m; time still counts from t0
	got := StageTimes(journal, "%2", at(60), at(90))
	if got[Executing] != 30*time.Minute || got[Reviewing] != 60*time.Minute {
		t.Fatalf("times = %v", got)
	}
	if es := events(journal, "%7"); len(es) != 0 {
		t.Fatalf("unsaved pane kept: %v", es)
	}
}
