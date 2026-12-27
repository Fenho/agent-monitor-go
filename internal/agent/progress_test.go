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
