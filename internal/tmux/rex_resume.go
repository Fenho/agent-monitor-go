package tmux

import (
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"strings"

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
