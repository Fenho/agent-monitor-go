package tmux

import (
	"bytes"
	"slices"
	"testing"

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
