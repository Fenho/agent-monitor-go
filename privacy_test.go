package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestNoPersonalData(t *testing.T) {
	dir := os.Getenv("XDG_CONFIG_HOME")
	if dir == "" {
		dir = filepath.Join(os.Getenv("HOME"), ".config")
	}
	data, err := os.ReadFile(filepath.Join(dir, "agent-monitor", "private-words"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	var words []*regexp.Regexp
	for _, w := range strings.Fields(string(data)) {
		words = append(words, regexp.MustCompile(`(?i)\b`+regexp.QuoteMeta(w)+`\b`))
	}
	files, err := exec.Command("git", "ls-files", "-z").Output()
	if err != nil {
		t.Fatal(err)
	}
	home := regexp.MustCompile(`/(Users|home)/[^/\r\n]+/`)
	for _, file := range strings.Split(strings.TrimSuffix(string(files), "\x00"), "\x00") {
		data, err := os.ReadFile(file)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range bytes.Split(data, []byte("\n")) {
			if file == "LICENSE" && bytes.HasPrefix(line, []byte("Copyright")) {
				continue
			}
			for _, m := range home.FindAll(line, -1) {
				if string(m) != "/Users/me/" {
					t.Errorf("%s:%d contains a home path", file, i+1)
				}
			}
			for _, w := range words {
				if w.Match(line) {
					t.Errorf("%s:%d contains a private word", file, i+1)
				}
			}
		}
	}
}
