package tmux

import (
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/Fenho/agent-monitor-go/internal/agent"
)

// Build argv from scratch. In particular, never replay an interactive prompt.
func reportArgs(kind agent.Kind, id string) []string {
	if !codexThreadID.MatchString(id) {
		return nil
	}
	switch kind {
	case agent.KindCodex:
		return []string{"codex", "resume", id}
	case agent.KindAntigravity:
		return []string{"agy", "--remote-control", "--resume", id}
	}
	return nil
}

// A nil command clears the owner's previous report.
func resumeFrame(pid int, now int64, argv []string, token []byte) []byte {
	body := fmt.Sprintf("pid=%d:time=%d:", pid, now)
	if argv == nil {
		body += "clear=1"
	} else {
		args := make([]string, len(argv))
		for i, arg := range argv {
			args[i] = base64.StdEncoding.EncodeToString([]byte(arg))
		}
		body += "argv=" + strings.Join(args, ",")
	}
	h := sha256.New()
	h.Write([]byte(body + ":"))
	h.Write(token)
	return []byte(fmt.Sprintf("\x1b]7577;%s:mac=%x\x1b\\", body, h.Sum(nil)))
}

type identity struct {
	pid           int
	start, device int64
	name          string
}

type resumeRecord struct {
	owner   identity
	id      string
	checked time.Time
}

type resumeCache map[string]resumeRecord

func recorded(block string, pid int, args []string) bool {
	var result struct {
		Records []struct {
			Owner           struct{ PID int }
			Command         []string
			Chosen, Trusted bool
		}
	}
	if blockJSON(&result, block, "block", "call", "program_resume_records") != nil {
		return false
	}
	for _, r := range result.Records {
		if r.Owner.PID != pid {
			continue
		}
		if args == nil {
			return false
		}
		if r.Chosen && r.Trusted && slices.Equal(r.Command, args) {
			return true
		}
	}
	return args == nil
}

// Resolve the title every pass. A pid-bound hint can bootstrap a first
// report, but must never roll a known conversation back after /new.
func conversation(p pane, owner identity, previous resumeRecord, ids codexIDs, agyID string) string {
	if owner.name == "agy" {
		if agyID != "" {
			return agyID
		}
		if previous.id != "" {
			_, err := os.Stat(filepath.Join(antigravityDir(), "conversations", previous.id+".db"))
			if !os.IsNotExist(err) {
				return previous.id
			}
		}
		return ""
	}
	if id := ids.resolve(p.title); id != "" {
		return id
	}
	if previous.id != "" {
		if _, exists := ids[previous.id]; exists || ids == nil {
			return previous.id
		}
		return ""
	}
	pid, id, _ := strings.Cut(p.codexSession, " ")
	if _, indexed := ids[id]; indexed && previous.owner.pid == 0 && pid == strconv.Itoa(owner.pid) && codexThreadPrefix(p.title) == "" {
		return id
	}
	return ""
}

type resumeReporter struct {
	write func(string, identity, []string) bool
	check func(string, int, []string) bool
}

func (cache resumeCache) update(p pane, owner identity, ids codexIDs, agyID string) bool {
	return (resumeReporter{writeResume, recorded}).report(cache, p, owner, ids, agyID)
}

func (r resumeReporter) report(cache resumeCache, p pane, owner identity, ids codexIDs, agyID string) bool {
	old := cache[p.id]
	if old.owner != owner {
		old = resumeRecord{}
	}
	id := conversation(p, owner, old, ids, agyID)
	// A restarted watcher may find a newer record than the pid hint.
	if id != "" && owner.name == "codex" && old.owner.pid == 0 && ids.resolve(p.title) == "" && !r.check(p.id, owner.pid, nil) {
		return false
	}
	kind := classifyCmd(owner.name)
	args := reportArgs(kind, id)
	if args == nil && (id != "" || old.owner.pid == 0 || (old.id == "" && !old.checked.IsZero())) {
		return false
	}
	if old.id == id && time.Since(old.checked) < 3*time.Minute {
		return true
	}
	if old.id != id || !r.check(p.id, owner.pid, args) {
		if !r.write(p.id, owner, args) {
			return false
		}
		// Rex may consume the tty write after the immediate check.
		cache[p.id] = resumeRecord{owner: owner, id: id}
		if !r.check(p.id, owner.pid, args) {
			return false
		}
	}
	cache[p.id] = resumeRecord{owner, id, time.Now()}
	return true
}

func sameTerminal(want, got identity, fg rexProc, device int64) bool {
	return want.pid > 0 && want.start > 0 && want == got && fg.PID == want.pid && fg.Name == want.name && device == want.device
}

func writeResume(block string, owner identity, args []string) bool {
	out, err := exec.Command("ps", "-p", strconv.Itoa(owner.pid), "-o", "tty=").Output()
	tty := strings.TrimSpace(string(out))
	if err != nil || !strings.HasPrefix(tty, "tty") || strings.Contains(tty, "/") {
		return false
	}
	fd, err := unix.Open("/dev/"+tty, unix.O_WRONLY|unix.O_NOCTTY|unix.O_NONBLOCK|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return false
	}
	defer unix.Close(fd)
	var stat unix.Stat_t
	if unix.Fstat(fd, &stat) != nil || stat.Mode&unix.S_IFMT != unix.S_IFCHR {
		return false
	}
	token := resumeToken(owner.pid)
	if len(token) == 0 {
		return false
	}
	frame := resumeFrame(owner.pid, time.Now().Unix(), args, token)
	clear(token)
	_, fg, err := process(block)
	got, ok := foregroundIdentity(owner.pid)
	if err != nil || !ok {
		return false
	}
	return writeVerified(fd, frame, owner, got, fg, int64(stat.Rdev))
}

func writeVerified(fd int, frame []byte, owner, got identity, fg rexProc, device int64) bool {
	if !sameTerminal(owner, got, fg, device) {
		return false
	}
	n, err := unix.Write(fd, frame)
	return err == nil && n == len(frame)
}

// ReportCodexBlock is a single-block diagnostic. It never runs Scan,
// notifications, or the monitor's state reconciliation.
func ReportCodexBlock(block string) bool {
	_, fg, err := process(block)
	if err != nil || fg.Name != "codex" {
		return false
	}
	owner, ok := foregroundIdentity(fg.PID)
	if !ok || owner.name != "codex" {
		return false
	}
	var t struct{ Title string }
	if blockJSON(&t, block, "block", "call", "title") != nil {
		return false
	}
	return resumeCache{}.update(pane{id: block, title: t.Title}, owner, readCodexIDs(), "")
}

// The process tree may have selected an older, suspended shell job.
func includeForegroundAgy(pids []string, panes []pane) []string {
	for _, p := range panes {
		if p.owner.name == "agy" {
			pid := strconv.Itoa(p.owner.pid)
			if !slices.Contains(pids, pid) {
				pids = append(pids, pid)
			}
		}
	}
	return pids
}
