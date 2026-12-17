package tmux

import (
	"path/filepath"
	"testing"
)

func TestCodexTitleResolution(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CODEX_HOME", home)
	const id = "01a28071-0988-73f3-b84b-7c1a41234567"
	if got := readCodexIDs().resolve(id); got != "" {
		t.Fatalf("missing index returned %q", got)
	}
	put(t, filepath.Join(home, "session_index.jsonl"), `{"id":"`+id+`"}
{"id":"`+id+`","thread_name":"renamed"}
{"id":"aaaaaaaa-0988-73f3-b84b-7c1a4"}
{"id":"01a28071-0988-73f3-b84b-7c1a51234567"}
`)
	ids := readCodexIDs()
	for _, tc := range []struct{ name, title, want string }{
		{"unique", id[:29] + "... | topic", id},
		{"unicode", id[:29] + "… | topic", id},
		{"full", id, id},
		{"truncated index ID", "aaaaaaaa-0988-73f3-b84b-7c1a4...", ""},
		{"unknown", "ffffffff-0988-73f3-b84b-7c1a4...", ""},
		{"ambiguous", id[:28] + "... | topic", ""},
		{"missing", "topic | " + id, ""},
		{"short", id[:19] + "...", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := ids.resolve(tc.title); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}
