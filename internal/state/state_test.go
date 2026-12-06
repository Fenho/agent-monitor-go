package state

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestReadParsesStateAndTimestamp(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "42"), []byte("state=thinking\nts=1700000000\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	st, ts := Read(dir, "42")
	if st != Thinking {
		t.Errorf("state = %v, want Thinking", st)
	}
	if ts.Unix() != 1700000000 {
		t.Errorf("ts = %d, want 1700000000", ts.Unix())
	}
}

func TestReadMissingFileIsUnknown(t *testing.T) {
	st, ts := Read(t.TempDir(), "nope")
	if st != Unknown {
		t.Errorf("state = %v, want Unknown", st)
	}
	if !ts.IsZero() {
		t.Errorf("ts = %v, want zero", ts)
	}
}

func TestLabels(t *testing.T) {
	cases := map[State]string{
		Thinking: "THINKING", Waiting: "WAITING", Done: "DONE", Idle: "IDLE", Unknown: "UNKNOWN",
	}
	for st, want := range cases {
		if got := st.Label(); got != want {
			t.Errorf("%v.Label() = %q, want %q", st, got, want)
		}
	}
}

func TestSpinnerFrameWraps(t *testing.T) {
	// any frame index, positive or negative, must yield a single glyph (no panic)
	for _, f := range []int{0, 3, 100, -1, -7} {
		if got := Thinking.Icon(f); got == "" {
			t.Errorf("Thinking.Icon(%d) empty", f)
		}
	}
}

func TestFromPane(t *testing.T) {
	cases := map[string]State{
		"✻ Pondering… (12s · esc to interrupt)":                                   Thinking,
		"Do you want to proceed?\n❯ 1. Yes\n  2. No":                              Waiting,
		"✻ Sautéed for 15s · done\n❯ ":                                            Idle,
		"● Running (ls)\n⣷  Running command... 8s\n> \n-- INSERT -- esc to cancel": Thinking,
		"● Running (ls)\n> \n-- INSERT -- esc to cancel    auto · Gemini 4 Neon":   Thinking,
		"Allow execution of: rm -rf tmp\n● 1. Allow once\n  2. No\nesc to cancel":  Waiting,
		"Run command outside sandbox?\n❯ 1. Allow\n  2. Deny\nesc to cancel":                                             Waiting,
		"Which option?\n❯ 1. (Recommended) Yes\n  2. No\n  3. Other\nEnter to select · ↑/↓ to navigate · Esc to cancel": Waiting,
		"Which option?\n▸ 1. Option A\n  2. Option B\nEnter to confirm · esc to cancel":                                 Waiting,
		"Updated FromPane to match (Enter to select, Allow once)\n───\n>\n───\n-- INSERT --    auto · Gemini 4 Neon":    Idle,
		"● Ran (go test)\n> \n-- INSERT --    auto · Gemini 4 Neon · high":                                              Idle,
		"⠋ Thinking... (esc to cancel, 5s)\n> ":                                   Thinking,
		"var spinnerFrames = []rune{'⠋', '⠙'}\n> ":                                Idle,
	}
	for in, want := range cases {
		if got := FromPane(in); got != want {
			t.Errorf("FromPane(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestWriteReadNewestAndClearDone(t *testing.T) {
	dir := t.TempDir()
	t1 := time.Unix(1_700_000_000, 0)
	t2 := t1.Add(30 * time.Second)

	if err := Write(dir, "48", Thinking, t1); err != nil {
		t.Fatal(err)
	}
	if err := Write(dir, "conv-1", Done, t2); err != nil {
		t.Fatal(err)
	}

	st, ts := ReadNewest(dir, "48", "conv-1")
	if st != Done || !ts.Equal(t2) {
		t.Fatalf("ReadNewest = (%v, %v), want (Done, %v)", st, ts, t2)
	}

	if keys := DoneKeys(dir); len(keys) != 1 || keys[0] != "conv-1" {
		t.Fatalf("DoneKeys = %v, want [conv-1]", keys)
	}

	// ClearDone clears Done -> Idle but leaves Thinking untouched.
	if err := ClearDone(dir, "48", "conv-1"); err != nil {
		t.Fatal(err)
	}
	if st, _ := Read(dir, "48"); st != Thinking {
		t.Errorf("Thinking was overwritten: %v", st)
	}
	if st, _ := Read(dir, "conv-1"); st != Idle {
		t.Errorf("Done was not cleared: %v", st)
	}
	if keys := DoneKeys(dir); len(keys) != 0 {
		t.Errorf("DoneKeys after clear = %v, want empty", keys)
	}
}
