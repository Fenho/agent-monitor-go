package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestProgressRenameReuseRestartAndMove(t *testing.T) {
	root := t.TempDir()
	err := WithProgress(root, func(b *Book) error {
		p := Progress{Name: "old", Goal: "publish", Milestones: []Milestone{{Text: "index"}}}
		id, err := b.Save("", p)
		if err != nil {
			return err
		}
		live := map[string]string{"new": id, "old": ""}
		if b.Resolve("new", "", live) != id || b.Resolve("old", "", live) != "" {
			t.Fatal("rename and reuse")
		}
		p.Name = "new"
		if _, err = b.Save(id, p); err != nil {
			return err
		}
		if b.Resolve("new", "", nil) != id {
			t.Fatal("restart")
		}
		p.RexID = "destination"
		if _, err = b.Save(id, p); err != nil {
			return err
		}
		got := b.Notes[b.Resolve("renamed", "destination", nil)]
		if got.Goal != "publish" || got.Milestones[0].Text != "index" || b.Resolve("new", "", live) != "" {
			t.Fatal("move")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
func TestProgressConcurrentHostileAndDamaged(t *testing.T) {
	root := t.TempDir()
	done := make(chan error, 2)
	for range 2 {
		go func() {
			done <- WithProgress(root, func(b *Book) error {
				name := "../../escape"
				id := b.Resolve(name, "", nil)
				p := b.Notes[id]
				p.Name = name
				if err := p.Edit([]string{"milestone", "add", "\033\n" + strings.Repeat("x", 400)}, time.Now()); err != nil {
					return err
				}
				_, err := b.Save(id, p)
				return err
			})
		}()
	}
	for range 2 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	if err := WithProgress(root, func(b *Book) error {
		if len(b.Notes) != 1 {
			t.Fatal(b.Notes)
		}
		for id, p := range b.Notes {
			if len(p.Milestones) != 2 || p.Milestones[0].Text != strings.Repeat("x", 240) {
				t.Fatal(p)
			}
			path := filepath.Join(b.dir, id+".json")
			for f, mode := range map[string]os.FileMode{path: 0600, b.dir: 0700} {
				info, err := os.Stat(f)
				if err != nil || info.Mode().Perm() != mode {
					t.Fatal(f)
				}
			}
			return os.WriteFile(path, []byte("{"), 0600)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := WithProgress(root, func(b *Book) error {
		if len(b.Notes) != 0 {
			t.Fatal("damaged")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestProgressMilestoneRenameKeepsEvidenceAndLoadsSavedNotes(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "progress")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	// Note in the existing JSON format saved by the previous version.
	id := "0123456789abcdef0123456789abcdef"
	saved := `{
  "Name": "orchard",
  "RexID": "",
  "Goal": "open the orchard to visitors",
  "Next": "Listen to the draft tour and approve it",
  "Waiting": "me",
  "Updated": "2026-12-20T10:00:00Z",
  "Asked": "2026-12-20T10:00:00Z",
  "Suggested": true,
  "Milestones": [
    {
      "Text": "map all orchard walking paths thoroughly",
      "Evidence": "PR #12 merged",
      "Done": "2026-12-18T14:30:00Z"
    },
    {
      "Text": "label trees",
      "Evidence": "",
      "Done": "0001-01-01T00:00:00Z"
    }
  ]
}`
	if err := os.WriteFile(filepath.Join(dir, id+".json"), []byte(saved), 0600); err != nil {
		t.Fatal(err)
	}
	var origDone time.Time
	renameAt := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	if err := WithProgress(root, func(b *Book) error {
		p, ok := b.Notes[id]
		if !ok {
			t.Fatalf("saved note did not load: %+v", b.Notes)
		}
		if p.Goal != "open the orchard to visitors" || !p.Suggested || len(p.Milestones) != 2 {
			t.Fatalf("unexpected loaded note: %+v", p)
		}
		origDone = p.Milestones[0].Done
		if err := p.Edit([]string{"milestone", "rename", "1", "paths", "mapped"}, renameAt); err != nil {
			t.Fatal(err)
		}
		if err := p.Edit([]string{"milestone", "rename", "1"}, renameAt); err == nil {
			t.Fatal("expected error for missing text")
		}
		if err := p.Edit([]string{"milestone", "rename", "9", "nope"}, renameAt); err == nil {
			t.Fatal("expected error for out-of-range milestone")
		}
		_, err := b.Save(id, p)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	// Reload from disk and verify the rename persisted with done date and evidence intact.
	if err := WithProgress(root, func(b *Book) error {
		p, ok := b.Notes[id]
		if !ok {
			t.Fatalf("reloaded note missing: %+v", b.Notes)
		}
		if p.Milestones[0].Text != "paths mapped" {
			t.Fatalf("reloaded text = %q", p.Milestones[0].Text)
		}
		if !p.Milestones[0].Done.Equal(origDone) || p.Milestones[0].Evidence != "PR #12 merged" {
			t.Fatalf("reloaded rename lost done/evidence: %+v", p.Milestones[0])
		}
		if !p.Updated.Equal(renameAt) {
			t.Fatalf("reloaded updated = %v, want %v", p.Updated, renameAt)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
