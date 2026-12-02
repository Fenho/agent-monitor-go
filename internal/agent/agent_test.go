package agent

import (
	"path/filepath"
	"testing"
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
