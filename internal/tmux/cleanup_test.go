package tmux

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Fenho/agent-monitor-go/internal/agent"
)

func run(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func write(t *testing.T, path, s string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

// rig is a throwaway origin, a main checkout and a linked worktree on branch
// feat holding one commit that is already on origin/main.
type rig struct{ origin, main, wt, trash string }

func newRig(t *testing.T) rig {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	for _, k := range []string{"GIT_AUTHOR", "GIT_COMMITTER"} {
		t.Setenv(k+"_NAME", "t")
		t.Setenv(k+"_EMAIL", "t@example.com")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	r := rig{filepath.Join(root, "origin.git"), filepath.Join(root, "main"), filepath.Join(root, "wt"), filepath.Join(root, "trash")}
	run(t, root, "init", "-q", "--bare", "-b", "main", r.origin)
	run(t, root, "clone", "-q", r.origin, r.main)
	write(t, filepath.Join(r.main, ".gitignore"), ".env\nbuild/\n")
	write(t, filepath.Join(r.main, "a.txt"), "a\n")
	run(t, r.main, "add", "-A")
	run(t, r.main, "commit", "-qm", "base")
	run(t, r.main, "push", "-q", "origin", "HEAD:main")
	run(t, r.main, "worktree", "add", "-q", "-b", "feat", r.wt)
	write(t, filepath.Join(r.wt, "feat.txt"), "feat\n")
	run(t, r.wt, "add", "-A")
	run(t, r.wt, "commit", "-qm", "feat")
	run(t, r.wt, "push", "-q", "origin", "feat:main") // merged
	return r
}

var noPanes = func() ([]string, error) { return nil, nil }

func (r rig) clean(panes func() ([]string, error)) string {
	return strings.Join(cleanupWorktree(r.wt, panes, r.trash, time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)), "; ")
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

func (r rig) branchExists(t *testing.T) bool {
	return exec.Command("git", "-C", r.main, "rev-parse", "-q", "--verify", "refs/heads/feat").Run() == nil
}

func TestCleanupRemovesMergedCleanWorktree(t *testing.T) {
	r := newRig(t)
	got := r.clean(noPanes)
	if !strings.Contains(got, "removed worktree") || !strings.Contains(got, "removed branch feat") {
		t.Fatalf("got %q", got)
	}
	if exists(r.wt) || r.branchExists(t) {
		t.Fatal("worktree or branch still there")
	}
	if !exists(filepath.Join(r.trash, "wt-20260102-030405", "feat.txt")) {
		t.Fatal("worktree is not in the Trash folder")
	}
	if strings.Contains(run(t, r.main, "worktree", "list"), "wt") {
		t.Fatal("worktree not pruned")
	}
}

func TestCleanupIgnoredFilesGoToTrash(t *testing.T) { // ignored files are allowed: the Trash is the net
	r := newRig(t)
	write(t, filepath.Join(r.wt, ".env"), "SECRET=1\n") // differs from any copy elsewhere
	if err := os.Mkdir(filepath.Join(r.wt, "build"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(r.wt, "build", "out.bin"), "hard to regenerate")
	got := r.clean(noPanes)
	if !strings.Contains(got, "removed worktree") || exists(r.wt) {
		t.Fatalf("got %q", got)
	}
	b, err := os.ReadFile(filepath.Join(r.trash, "wt-20260102-030405", ".env"))
	if err != nil || string(b) != "SECRET=1\n" || !exists(filepath.Join(r.trash, "wt-20260102-030405", "build", "out.bin")) {
		t.Fatalf("ignored files not recoverable from the Trash: %v", err)
	}
}

func TestCleanupKeeps(t *testing.T) {
	cases := []struct {
		name  string
		setup func(t *testing.T, r *rig)
		panes func(r rig) func() ([]string, error)
		want  string // the reason shown
	}{
		{"unpushed commit", func(t *testing.T, r *rig) {
			write(t, filepath.Join(r.wt, "new.txt"), "x")
			run(t, r.wt, "add", "-A")
			run(t, r.wt, "commit", "-qm", "unpushed")
		}, nil, "not merged"},
		{"modified file", func(t *testing.T, r *rig) { write(t, filepath.Join(r.wt, "feat.txt"), "changed") }, nil, "uncommitted or untracked"},
		{"staged file", func(t *testing.T, r *rig) {
			write(t, filepath.Join(r.wt, "s.txt"), "x")
			run(t, r.wt, "add", "s.txt")
		}, nil, "uncommitted or untracked"},
		{"untracked file", func(t *testing.T, r *rig) { write(t, filepath.Join(r.wt, "u.txt"), "x") }, nil, "uncommitted or untracked"},
		{"skip-worktree file", func(t *testing.T, r *rig) {
			run(t, r.wt, "update-index", "--skip-worktree", "feat.txt")
			write(t, filepath.Join(r.wt, "feat.txt"), "hidden edit")
		}, nil, "assume-unchanged or skip-worktree"},
		{"assume-unchanged file", func(t *testing.T, r *rig) {
			run(t, r.wt, "update-index", "--assume-unchanged", "feat.txt")
			write(t, filepath.Join(r.wt, "feat.txt"), "hidden edit")
		}, nil, "assume-unchanged or skip-worktree"},
		{"detached HEAD", func(t *testing.T, r *rig) { run(t, r.wt, "checkout", "-q", "--detach") }, nil, "detached"},
		{"locked worktree", func(t *testing.T, r *rig) { run(t, r.main, "worktree", "lock", r.wt) }, nil, "locked"},
		{"pane inside it", nil, func(r rig) func() ([]string, error) {
			return func() ([]string, error) { return []string{r.main, r.wt + "-other", r.wt + "/sub"}, nil }
		}, "tmux pane is working in it"},
		{"pane list fails", nil, func(rig) func() ([]string, error) {
			return func() ([]string, error) { return nil, fmt.Errorf("no server") }
		}, "can't list tmux panes"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t)
			if c.setup != nil {
				c.setup(t, &r)
			}
			panes := noPanes
			if c.panes != nil {
				panes = c.panes(r)
			}
			got := r.clean(panes)
			if !strings.HasPrefix(got, "kept worktree: ") || !strings.Contains(got, c.want) {
				t.Fatalf("got %q, want kept with %q", got, c.want)
			}
			if !exists(r.wt) || !r.branchExists(t) {
				t.Fatal("worktree or branch was removed")
			}
		})
	}
}

func TestCleanupLeavesMainCheckoutAlone(t *testing.T) {
	r := newRig(t)
	got := strings.Join(cleanupWorktree(r.main, noPanes, r.trash, time.Now()), "; ")
	if !strings.Contains(got, "kept worktree: a main checkout") || !exists(filepath.Join(r.main, "a.txt")) || !exists(filepath.Join(r.main, ".git")) {
		t.Fatalf("got %q", got)
	}
}

func TestCleanupKeepsSubdirOfWorktree(t *testing.T) {
	r := newRig(t)
	sub := filepath.Join(r.wt, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	got := strings.Join(cleanupWorktree(sub, noPanes, r.trash, time.Now()), "; ")
	if !strings.Contains(got, "not the top of the worktree") || !exists(sub) {
		t.Fatalf("got %q", got)
	}
}

func TestCleanupHeadMovedDuringCheck(t *testing.T) {
	r := newRig(t)
	n := 0
	got := r.clean(func() ([]string, error) { // the recheck is the second call
		if n++; n == 2 {
			write(t, filepath.Join(r.wt, "late.txt"), "x")
			run(t, r.wt, "add", "-A")
			run(t, r.wt, "commit", "-qm", "late")
		}
		return nil, nil
	})
	if !strings.Contains(got, "kept worktree: HEAD moved") || !exists(r.wt) || !r.branchExists(t) {
		t.Fatalf("got %q", got)
	}
}

func TestCleanupFileAppearsDuringCheck(t *testing.T) {
	r := newRig(t)
	n := 0
	got := r.clean(func() ([]string, error) {
		if n++; n == 2 {
			write(t, filepath.Join(r.wt, "late.txt"), "x")
		}
		return nil, nil
	})
	if !strings.Contains(got, "kept worktree: uncommitted or untracked files (appeared") || !exists(r.wt) {
		t.Fatalf("got %q", got)
	}
}

func TestCleanupKeepsMovedBranch(t *testing.T) {
	r := newRig(t)
	base := run(t, r.main, "rev-parse", "main")
	beforeMove = func() { run(t, r.main, "update-ref", "refs/heads/feat", base) } // someone moves it after the check
	t.Cleanup(func() { beforeMove = func() {} })
	got := r.clean(noPanes)
	if !strings.Contains(got, "removed worktree") || !strings.Contains(got, "kept branch feat: moved") {
		t.Fatalf("got %q", got)
	}
	if !r.branchExists(t) || run(t, r.main, "rev-parse", "refs/heads/feat") != base {
		t.Fatal("moved branch was deleted")
	}
}

func TestCleanupNeverDeletesMain(t *testing.T) {
	r := newRig(t)
	run(t, r.wt, "checkout", "-q", "-b", "other")
	run(t, r.main, "checkout", "-q", "--detach")
	run(t, r.wt, "checkout", "-q", "main")
	got := r.clean(noPanes)
	if !strings.Contains(got, "kept branch: main") || exec.Command("git", "-C", r.main, "rev-parse", "-q", "--verify", "refs/heads/main").Run() != nil {
		t.Fatalf("got %q", got)
	}
}

// ghStub puts a fake gh on PATH that prints json.
func ghStub(t *testing.T, json string) {
	t.Helper()
	bin := t.TempDir()
	write(t, filepath.Join(bin, "gh"), "#!/bin/sh\nprintf '%s' \"$GH_JSON\"\n")
	if err := os.Chmod(filepath.Join(bin, "gh"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("GH_JSON", json)
}

// squashed: feat has a commit that is not an ancestor of origin/main, but a
// different commit on origin/main stands in for it (a squash merge).
func squashed(t *testing.T) (r rig, tip, squash string) {
	r = newRig(t)
	run(t, r.wt, "checkout", "-q", "-B", "feat", "main")
	write(t, filepath.Join(r.wt, "work.txt"), "w")
	run(t, r.wt, "add", "-A")
	run(t, r.wt, "commit", "-qm", "work")
	tip = run(t, r.wt, "rev-parse", "HEAD")
	run(t, r.main, "pull", "-q", "--ff-only", "origin", "main")
	write(t, filepath.Join(r.main, "squash.txt"), "w")
	run(t, r.main, "add", "-A")
	run(t, r.main, "commit", "-qm", "squash")
	run(t, r.main, "push", "-q", "origin", "HEAD:main")
	return r, tip, run(t, r.main, "rev-parse", "HEAD")
}

func TestCleanupPullRequest(t *testing.T) {
	pr := func(state, base, head, merge string) string {
		return fmt.Sprintf(`{"state":%q,"baseRefName":%q,"headRefOid":%q,"mergeCommit":{"oid":%q}}`, state, base, head, merge)
	}
	cases := []struct {
		name string
		json func(tip, squash string) string
		want string
	}{
		{"merged into main at the tip", func(tip, sq string) string { return pr("MERGED", "main", tip, sq) }, "removed worktree"},
		{"open", func(tip, sq string) string { return pr("OPEN", "main", tip, sq) }, "kept worktree: branch feat is not merged"},
		{"merged into another branch", func(tip, sq string) string { return pr("MERGED", "dev", tip, sq) }, "kept worktree: branch feat is not merged"},
		{"head moved since the merge", func(tip, sq string) string { return pr("MERGED", "main", "deadbeef", sq) }, "kept worktree: branch feat is not merged"},
		{"merge commit not in main", func(tip, sq string) string { return pr("MERGED", "main", tip, tip) }, "kept worktree: branch feat is not merged"},
		{"gh prints junk", func(tip, sq string) string { return "not json" }, "kept worktree: branch feat is not merged"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r, tip, sq := squashed(t)
			ghStub(t, c.json(tip, sq))
			if got := r.clean(noPanes); !strings.Contains(got, c.want) {
				t.Fatalf("got %q, want %q", got, c.want)
			}
		})
	}
	t.Run("no gh at all", func(t *testing.T) {
		r, _, _ := squashed(t)
		t.Setenv("PATH", filepath.Dir(mustLook(t, "git")))
		if got := r.clean(noPanes); !strings.Contains(got, "kept worktree: branch feat is not merged") {
			t.Fatalf("got %q", got)
		}
	})
}

func mustLook(t *testing.T, name string) string {
	p, err := exec.LookPath(name)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestCleanupFetchFails(t *testing.T) {
	r := newRig(t)
	run(t, r.wt, "remote", "set-url", "origin", filepath.Join(filepath.Dir(r.origin), "gone.git"))
	if got := r.clean(noPanes); !strings.Contains(got, "kept worktree: can't fetch origin main") || !exists(r.wt) {
		t.Fatalf("got %q", got)
	}
}

func TestCleanupWithoutDirOrShared(t *testing.T) {
	r := newRig(t)
	data := t.TempDir()
	rep := agent.ReportsDir(data)
	if got := Cleanup(data, "%5", &agent.Report{}); !strings.Contains(got[0], "kept worktree: record has no directory") {
		t.Fatalf("got %q", got)
	}
	if got := Cleanup(data, "%5", nil); !strings.Contains(got[0], "no directory") {
		t.Fatalf("got %q", got)
	}
	_ = agent.WriteReport(rep, "5", agent.Report{Dir: r.wt})
	_ = agent.WriteReport(rep, "6", agent.Report{Dir: r.wt}) // another unshipped worker, same directory
	if got := Cleanup(data, "%5", &agent.Report{Dir: r.wt}); !strings.Contains(got[0], "another worker's record has the same directory") || !exists(r.wt) {
		t.Fatalf("got %q", got)
	}
}

func TestSharedDir(t *testing.T) {
	rep := t.TempDir()
	_ = agent.WriteReport(rep, "5", agent.Report{Dir: "/w/a"})
	if sharedDir(rep, "5", "/w/a") {
		t.Fatal("its own record is not another worker")
	}
	_ = agent.WriteReport(rep, "6", agent.Report{Dir: "/w/b"})
	_ = agent.WriteReport(rep, "7", agent.Report{}) // older record without dir=
	if sharedDir(rep, "5", "/w/a") {
		t.Fatal("different directories")
	}
	_ = agent.WriteReport(rep, "8", agent.Report{Dir: "/w/a"})
	if !sharedDir(rep, "5", "/w/a") {
		t.Fatal("same directory not seen")
	}
	if err := os.Remove(filepath.Join(rep, "8")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(rep, "9"), 0o755); err != nil { // can't be read as a file
		t.Fatal(err)
	}
	if !sharedDir(rep, "5", "/w/a") {
		t.Fatal("an unreadable record must count as a match")
	}
}

func TestReportDirRoundTrip(t *testing.T) {
	dir := t.TempDir()
	_ = agent.WriteReport(dir, "3", agent.Report{Task: "t", CLI: "agy", Dir: "/real/path"})
	if r := agent.ReadReport(dir, "3"); r == nil || r.Dir != "/real/path" {
		t.Fatalf("dir= lost: %+v", r)
	}
}

func TestCleanupSiblingWithSamePrefixDoesNotBlock(t *testing.T) {
	r := newRig(t)
	got := r.clean(func() ([]string, error) { return []string{r.wt + "-other", filepath.Dir(r.wt)}, nil })
	if !strings.Contains(got, "removed worktree") {
		t.Fatalf("got %q", got)
	}
}

func TestCleanupNeverMovesOntoTrashContent(t *testing.T) {
	r := newRig(t)
	old := filepath.Join(r.trash, "wt-20260102-030405")
	if err := os.MkdirAll(old, 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(old, "precious"), "keep me")
	got := r.clean(noPanes)
	if !strings.Contains(got, "removed worktree") || !exists(filepath.Join(old, "precious")) || exists(filepath.Join(old, "feat.txt")) ||
		!exists(filepath.Join(r.trash, "wt-20260102-030405-2", "feat.txt")) {
		t.Fatalf("got %q", got)
	}
}

func TestCleanupKeepsWorktreeWithAnotherInsideIt(t *testing.T) {
	r := newRig(t)
	run(t, r.main, "worktree", "add", "-q", "-b", "inner", filepath.Join(r.wt, "build", "inner")) // build/ is gitignored: status can't see it
	if got := r.clean(noPanes); !strings.Contains(got, "another worktree is inside it") || !exists(r.wt) || !r.branchExists(t) {
		t.Fatalf("got %q", got)
	}
}

func TestCleanupKeepsWorktreeWithSubmodules(t *testing.T) {
	r := newRig(t)
	if err := os.MkdirAll(filepath.Join(r.main, ".git", "worktrees", "wt", "modules", "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := r.clean(noPanes); !strings.Contains(got, "has submodules") || !exists(r.wt) {
		t.Fatalf("got %q", got)
	}
}

func TestCleanupKeepsOtherStaleWorktreeEntries(t *testing.T) {
	r := newRig(t)
	gone := filepath.Join(filepath.Dir(r.wt), "unplugged")
	run(t, r.main, "worktree", "add", "-q", "-b", "other", gone)
	if err := os.Rename(gone, gone+"-away"); err != nil { // its folder is missing, as on an unplugged drive
		t.Fatal(err)
	}
	if got := r.clean(noPanes); !strings.Contains(got, "removed worktree") {
		t.Fatalf("got %q", got)
	}
	if !strings.Contains(run(t, r.main, "worktree", "list"), "unplugged") {
		t.Fatal("another worktree's git entry was pruned")
	}
}

func TestSharedDirNestedAndSpaces(t *testing.T) {
	rep := t.TempDir()
	_ = agent.WriteReport(rep, "6", agent.Report{Dir: "/w/a/.x/inner"})
	if !sharedDir(rep, "5", "/w/a") { // a worker inside it
		t.Fatal("nested record not seen")
	}
	if !sharedDir(rep, "5", "/w/a/.x/inner/deeper") || !sharedDir(rep, "5", "/W/A/.X/INNER") { // around it, other case
		t.Fatal("enclosing or other-case dir not seen")
	}
	if sharedDir(rep, "5", "/w/a/.x/inner-other") {
		t.Fatal("a sibling with the same prefix is not shared")
	}
	_ = agent.WriteReport(rep, "7", agent.Report{Dir: "/w/two  spaces\nnewline"})
	if r := agent.ReadReport(rep, "7"); r.Dir != "" {
		t.Fatalf("a dir with a line break must be dropped: %q", r.Dir)
	}
	_ = agent.WriteReport(rep, "7", agent.Report{Dir: "/w/two  spaces"})
	if r := agent.ReadReport(rep, "7"); r.Dir != "/w/two  spaces" {
		t.Fatalf("spaces changed: %q", r.Dir)
	}
}
