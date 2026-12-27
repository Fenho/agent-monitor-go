package tmux

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

// children is this process's children, dead ones included, but not the ps that lists them.
func children(t *testing.T) (pids []string) {
	t.Helper()
	cmd := exec.Command("ps", "-axo", "pid=,ppid=")
	out, err := cmd.Output()
	if err != nil {
		t.Skip("ps unavailable: ", err)
	}
	self, ps := strconv.Itoa(os.Getpid()), strconv.Itoa(cmd.Process.Pid)
	for _, line := range strings.Split(string(out), "\n") {
		if f := strings.Fields(line); len(f) == 2 && f[1] == self && f[0] != ps {
			pids = append(pids, f[0])
		}
	}
	return pids
}

// The test binary refuses --backend and exits at once, like a watch that finds the lock taken.
func TestStartDetachedLeavesNoDeadProcess(t *testing.T) {
	before := len(children(t))
	startDetached("rex", "watch")
	deadline := time.Now().Add(10 * time.Second)
	for len(children(t)) > before {
		if time.Now().After(deadline) {
			t.Fatal("the finished process was never collected")
		}
		time.Sleep(50 * time.Millisecond)
	}
}
