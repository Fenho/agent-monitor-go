package tmux

import (
	"bytes"
	"io"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/Fenho/agent-monitor-go/internal/agent"
)

const firstThread = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"

func TestResumeWrap(t *testing.T) {
	token := []byte("dummy-token-replace-me")
	got := resumeFrame(90412, 1795543200, []string{"resume-wrap", "ssh", "devbox"}, token)
	if bytes.Contains(got, token) {
		t.Fatal("secret exposed")
	}
	if string(got) != "\x1b]7577;pid=90412:time=1795543200:argv=cmVzdW1lLXdyYXA=,c3No,ZGV2Ym94:mac=e76149d0ba54a83570ffab0583867dacdfa23928ba9d18604f0badea88b62b65\x1b\\" {
		t.Fatal("protocol vector mismatch")
	}
	if string(resumeFrame(74877, 1795543200, nil, token)) != "\x1b]7577;pid=74877:time=1795543200:clear=1:mac=c30603369f98fef581a4098be889175b0c74f0641e49f8b25f4326cb38f97c93\x1b\\" {
		t.Fatal("clear vector mismatch")
	}
}

func TestAgyNoPrompt(t *testing.T) {
	if !slices.Equal(reportArgs(agent.KindAntigravity, firstThread), []string{"agy", "--remote-control", "--resume", firstThread}) || reportArgs(agent.KindAntigravity, firstThread+" -i prompt") != nil {
		t.Fatal("unexpected arguments")
	}
}

func TestCodexNewAndClear(t *testing.T) {
	const next = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
	owner := identity{42, 100, 1, "codex"}
	p := pane{id: "block", codexSession: "42 " + firstThread, title: firstThread}
	cache := resumeCache{}
	var writes [][]string
	present := false
	r := resumeReporter{
		write: func(_ string, _ identity, args []string) bool {
			writes = append(writes, args)
			present = true
			return true
		},
		check: func(string, int, []string) bool { return present },
	}
	ids := codexIDs{firstThread: {}, next: {}}
	run := func() { r.report(cache, p, owner, ids, "") }
	run()
	p.title = next[:25] + "... | title"
	run()
	p.title = ""
	run()
	ids = nil
	run()
	ids = codexIDs{firstThread: {}}
	run()
	run()
	p.title = firstThread
	run()
	run()
	if len(writes) != 4 || !slices.Equal(writes[0], []string{"codex", "resume", firstThread}) || writes[1][2] != next || writes[2] != nil || writes[3][2] != firstThread {
		t.Fatalf("unexpected transitions %v", writes)
	}
	present = false
	old := cache[p.id]
	old.checked = time.Time{}
	cache[p.id] = old
	run()
	owner.start++
	run()
	if len(writes) != 6 {
		t.Fatal("missing record or reused PID not refreshed")
	}
}

func TestBackgroundAndReplacedPaneNoWrite(t *testing.T) {
	read, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer read.Close()
	owner := identity{42, 100, 1, "codex"}
	fg := rexProc{PID: 42, Name: "codex"}
	for _, tc := range []struct {
		got identity
		fg  rexProc
		dev int64
	}{
		{owner, rexProc{PID: 50, Name: "zsh"}, 1},
		{identity{42, 101, 1, "codex"}, fg, 1},
		{owner, rexProc{PID: 42, Name: "agy"}, 1},
		{owner, fg, 2},
		{identity{}, fg, 1},
	} {
		if writeVerified(int(write.Fd()), []byte("bad"), owner, tc.got, tc.fg, tc.dev) {
			t.Fatal("unsafe write")
		}
	}
	if !writeVerified(int(write.Fd()), []byte("ok"), owner, owner, fg, 1) {
		t.Fatal("control write failed")
	}
	write.Close()
	if data, err := io.ReadAll(read); err != nil || string(data) != "ok" {
		t.Fatal("unexpected output")
	}
}

func TestForegroundAgyBehindSuspendedJob(t *testing.T) {
	panes := []pane{{owner: identity{pid: 42, name: "agy"}}, {owner: identity{pid: 44, name: "agy"}}}
	if !slices.Equal(includeForegroundAgy([]string{"41", "44"}, panes), []string{"41", "44", "42"}) {
		t.Fatal("foreground PID missing or duplicated")
	}
}

func TestColdHintAndDelayedConfirmation(t *testing.T) {
	const next = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
	owner := identity{42, 100, 1, "codex"}
	p := pane{id: "block", codexSession: "42 " + firstThread}
	cache := resumeCache{}
	var writes []string
	r := resumeReporter{
		write: func(_ string, _ identity, args []string) bool { writes = append(writes, args[2]); return true },
		check: func(_ string, _ int, args []string) bool { return args != nil && args[2] == firstThread },
	}
	ids := codexIDs{firstThread: {}, next: {}}
	for _, title := range []string{"", firstThread, next, firstThread} {
		p.title = title
		r.report(cache, p, owner, ids, "")
	}
	if !slices.Equal(writes, []string{firstThread, next, firstThread}) {
		t.Fatalf("unexpected writes %v", writes)
	}
}
