package state

import (
	"os"
	"path/filepath"
	"testing"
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
		"✻ Pondering… (12s · esc to interrupt)":      Thinking,
		"Do you want to proceed?\n❯ 1. Yes\n  2. No": Waiting,
		"✻ Sautéed for 15s · done\n❯ ":               Idle,
	}
	for in, want := range cases {
		if got := FromPane(in); got != want {
			t.Errorf("FromPane(%q) = %v, want %v", in, got, want)
		}
	}
}
