package tmux

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/Fenho/agent-monitor-go/internal/agent"
)

// Cleanup runs after a worker is shipped: it moves the worker's git worktree to
// the macOS Trash and deletes its local branch, only when the work is saved on
// origin/main and nothing local would be lost (see cleanupWorktree). It returns
// one line per outcome, "kept: <reason>" when it leaves things alone.
// shippedPane is the shipped worker's pane (already killed); rec is its record.
func Cleanup(dataDir, shippedPane string, rec *agent.Report) []string {
	if rec == nil || rec.Dir == "" {
		return []string{"kept worktree: record has no directory (dispatched before cleanup existed)"}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return []string{"kept worktree: no home directory for the Trash: " + err.Error()}
	}
	key := strings.TrimPrefix(shippedPane, "%")
	if sharedDir(agent.ReportsDir(dataDir), key, rec.Dir) {
		return []string{"kept worktree: another worker's record has the same directory (or one can't be read)"}
	}
	return cleanupWorktree(rec.Dir, func() ([]string, error) { return otherPaneDirs(shippedPane) }, filepath.Join(home, ".Trash"), time.Now())
}

// sharedDir says whether a record other than key's has dir, or one inside it or around it. Every record left
// in the directory belongs to a worker that isn't shipped. One that can't be
// read counts as a match (fail closed).
func sharedDir(reports, key, dir string) bool {
	es, err := os.ReadDir(reports)
	if err != nil {
		return !os.IsNotExist(err)
	}
	for _, e := range es {
		if e.Name() == key {
			continue
		}
		if _, err := os.ReadFile(filepath.Join(reports, e.Name())); err != nil {
			return true
		}
		if r := agent.ReadReport(reports, e.Name()); r == nil || (r.Dir != "" && (inside(dir, r.Dir) || inside(r.Dir, dir))) {
			return true
		}
	}
	return false
}

// otherPaneDirs lists the cwd of every pane except the shipped one's, in this
// backend and in the other one if it is running (a tmux pane and a Rex pane can
// work in the same worktree). An error from a backend that is running keeps the
// worktree.
func otherPaneDirs(shippedPane string) ([]string, error) {
	other := Mux(tmuxMux{})
	if mux.Name() == "tmux" {
		other = rexMux{}
	}
	panes, err := mux.listPanes()
	if err != nil {
		return nil, err
	}
	if other.alive() {
		more, err := other.listPanes()
		if err != nil {
			return nil, err
		}
		panes = append(panes, more...)
	}
	var dirs []string
	for _, p := range panes {
		if p.id != shippedPane && p.path != "" {
			dirs = append(dirs, p.path)
		}
	}
	return dirs, nil
}

func git(dir string, args ...string) (string, error) {
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).Output()
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok && len(ee.Stderr) > 0 {
			err = fmt.Errorf("%w: %s", err, strings.TrimSpace(string(ee.Stderr)))
		}
		return "", fmt.Errorf("git %s: %w", args[0], err)
	}
	return strings.TrimSpace(string(out)), nil
}

// isAncestor: exit 0 yes, 1 no, anything else is an error.
func isAncestor(dir, a, b string) (bool, error) {
	err := exec.Command("git", "-C", dir, "merge-base", "--is-ancestor", a, b).Run()
	if err == nil {
		return true, nil
	}
	if ee, ok := err.(*exec.ExitError); ok && ee.ExitCode() == 1 {
		return false, nil
	}
	return false, err
}

// inside says whether p is dir or below it (case-insensitive: the macOS
// filesystem is, and a false match only means keeping).
func inside(dir, p string) bool {
	if real, err := filepath.EvalSymlinks(p); err == nil {
		p = real
	}
	dir, p = strings.ToLower(dir), strings.ToLower(p)
	return p == dir || strings.HasPrefix(p, dir+"/")
}

// lostWork returns why dir has local work git or the files would lose, or "".
func lostWork(dir string) (string, error) {
	st, err := git(dir, "status", "--porcelain", "--untracked-files=all")
	if err != nil {
		return "", err
	}
	if st != "" {
		return "uncommitted or untracked files", nil
	}
	ls, err := git(dir, "ls-files", "-v")
	if err != nil {
		return "", err
	}
	for _, l := range strings.Split(ls, "\n") {
		if l != "" && (l[0] >= 'a' && l[0] <= 'z' || l[0] == 'S') {
			return "a file is marked assume-unchanged or skip-worktree", nil
		}
	}
	return "", nil
}

// beforeMove runs right before the worktree is moved; tests use it to race the branch.
var beforeMove = func() {}

// cleanupWorktree is Cleanup's checks and moves, for the worktree at dir (a
// canonical path). panes lists the cwds of the panes that must not be inside
// it; it runs twice, before and just before the move. trash is the folder it
// is moved into.
func cleanupWorktree(dir string, panes func() ([]string, error), trash string, now time.Time) []string {
	keep := func(why string, err error) []string {
		if err != nil {
			why += ": " + err.Error()
		}
		return []string{"kept worktree: " + why}
	}
	busy := func() []string {
		ps, err := panes()
		if err != nil {
			return keep("can't list tmux panes", err)
		}
		for _, p := range ps {
			if inside(dir, p) {
				return keep("a tmux pane is working in it", nil)
			}
		}
		return nil
	}
	if r := busy(); r != nil {
		return r
	}
	abs := func(args ...string) (string, error) {
		return git(dir, append([]string{"rev-parse", "--path-format=absolute"}, args...)...)
	}
	gitDir, err := abs("--git-dir")
	if err != nil {
		return keep("not a git worktree", err)
	}
	common, err := abs("--git-common-dir")
	if err != nil {
		return keep("not a git worktree", err)
	}
	top, err := abs("--show-toplevel")
	if err != nil {
		return keep("not a git worktree", err)
	}
	if gitDir == common {
		return keep("a main checkout, not a linked worktree", nil)
	}
	if real, err := filepath.EvalSymlinks(top); err != nil || real != dir {
		return keep("its directory is not the top of the worktree", err)
	}
	if _, err := os.Stat(filepath.Join(gitDir, "locked")); err == nil {
		return keep("the worktree is locked", nil)
	}
	if _, err := os.Stat(filepath.Join(gitDir, "modules")); err == nil {
		return keep("it has submodules, whose git data lives in the worktree's git dir", nil)
	}
	wts, err := git(dir, "worktree", "list", "--porcelain")
	if err != nil {
		return keep("can't list worktrees", err)
	}
	for _, l := range strings.Split(wts, "\n") {
		if p, ok := strings.CutPrefix(l, "worktree "); ok && !strings.EqualFold(p, dir) && inside(dir, p) {
			return keep("another worktree is inside it: "+p, nil)
		}
	}
	ref, err := git(dir, "symbolic-ref", "-q", "HEAD")
	if err != nil || !strings.HasPrefix(ref, "refs/heads/") {
		return keep("HEAD is detached", nil)
	}
	branch := strings.TrimPrefix(ref, "refs/heads/")
	tip, err := git(dir, "rev-parse", "HEAD")
	if err != nil {
		return keep("can't read HEAD", err)
	}
	if why, err := lostWork(dir); err != nil || why != "" {
		return keep(why, err)
	}

	// Saved on the remote main?
	if _, err := git(dir, "fetch", "origin", "main"); err != nil {
		return keep("can't fetch origin main", err)
	}
	fetched, err := git(dir, "rev-parse", "FETCH_HEAD")
	if err != nil {
		return keep("can't read the fetched main", err)
	}
	saved, err := isAncestor(dir, tip, fetched)
	if err != nil {
		return keep("can't compare with origin/main", err)
	}
	if !saved {
		saved = prMerged(dir, branch, tip, fetched)
	}
	if !saved {
		return keep("branch "+branch+" is not merged into origin/main (and has no merged pull request at this commit)", nil)
	}

	// Recheck just before moving.
	if r := busy(); r != nil {
		return r
	}
	if cur, err := git(dir, "rev-parse", "HEAD"); err != nil || cur != tip {
		return keep("HEAD moved during the check", err)
	}
	if why, err := lostWork(dir); err != nil || why != "" {
		return keep(why+" (appeared during the check)", err)
	}
	beforeMove()
	if err := os.MkdirAll(trash, 0o755); err != nil {
		return keep("no Trash folder", err)
	}
	dest := filepath.Join(trash, filepath.Base(dir)+"-"+now.Format("20060102-150405"))
	for i := 2; ; i++ { // never move onto something already in the Trash
		if _, err := os.Lstat(dest); os.IsNotExist(err) {
			break
		}
		dest = fmt.Sprintf("%s-%s-%d", filepath.Join(trash, filepath.Base(dir)), now.Format("20060102-150405"), i)
	}
	if err := os.Rename(dir, dest); err != nil { // never copy-and-delete: another volume keeps it
		return keep("can't move it to the Trash", err)
	}
	lines := []string{"removed worktree " + filepath.Base(dir) + " (in the Trash as " + filepath.Base(dest) + ")"}
	// Drop this worktree's git entry only: `git worktree prune` would also drop
	// the entries of other worktrees whose folder is merely missing (an unplugged drive).
	if filepath.Dir(gitDir) == filepath.Join(common, "worktrees") {
		if err := os.RemoveAll(gitDir); err != nil {
			lines = append(lines, "couldn't remove its git entry: "+err.Error())
		}
	}
	switch {
	case branch == "main" || branch == "master":
		lines = append(lines, "kept branch: "+branch)
	default:
		// update-ref -d with the old value fails if the branch moved since the check.
		if err := exec.Command("git", "--git-dir="+common, "update-ref", "-d", "refs/heads/"+branch, tip).Run(); err != nil {
			lines = append(lines, "kept branch "+branch+": moved or can't delete")
		} else {
			lines = append(lines, "removed branch "+branch)
		}
	}
	return lines
}

// prMerged says, on GitHub only, whether branch's pull request was merged into
// main at exactly tip, with a merge commit that is in the fetched main.
func prMerged(dir, branch, tip, fetched string) bool {
	cmd := exec.Command("gh", "pr", "view", branch, "--json", "state,baseRefName,headRefOid,mergeCommit")
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		return false
	}
	var pr struct {
		State, BaseRefName, HeadRefOid string
		MergeCommit                    struct{ Oid string }
	}
	if json.Unmarshal(out, &pr) != nil || pr.State != "MERGED" || pr.BaseRefName != "main" ||
		pr.HeadRefOid != tip || pr.MergeCommit.Oid == "" {
		return false
	}
	ok, err := isAncestor(dir, pr.MergeCommit.Oid, fetched)
	return err == nil && ok
}
