// Package setup installs the optional agent workflow from a built checkout.
package setup

import (
	"cmp"
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

func configDir() string {
	return filepath.Join(cmp.Or(os.Getenv("XDG_CONFIG_HOME"), filepath.Join(os.Getenv("HOME"), ".config")), "agent-monitor")
}

func Project() (string, string, error) {
	root, err := os.Getwd()
	if err != nil {
		return "", "", err
	}
	if data, e := exec.Command("git", "rev-parse", "--path-format=absolute", "--git-common-dir").Output(); e == nil {
		root = strings.TrimSuffix(string(data), "\n")
		if filepath.Base(root) == ".git" {
			root = filepath.Dir(root)
		}
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return "", "", err
	}
	slug := strings.Trim(regexp.MustCompile(`[^a-z0-9]+`).ReplaceAllString(strings.ToLower(root), "-"), "-")
	if len(slug) > 160 {
		slug = slug[len(slug)-160:]
	}
	sum := sha256.Sum256([]byte(root))
	name := fmt.Sprintf("%s-%x.md", slug, sum[:8])
	return root, filepath.Join(configDir(), "projects", name), nil
}

func checkout() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	exe, err = filepath.EvalSymlinks(exe)
	if err != nil {
		return "", err
	}
	for _, script := range []string{"dispatch/usage", "council/ask", "dispatch/SKILL.md", "council/SKILL.md"} {
		if _, err := os.Stat(filepath.Join(filepath.Dir(exe), "skills", script)); err != nil {
			return "", fmt.Errorf("build agent-monitor in the checkout next to skills: %w", err)
		}
	}
	return exe, nil
}

func Usage() error {
	exe, err := checkout()
	if err != nil {
		return err
	}
	cmd := exec.Command(filepath.Join(filepath.Dir(exe), "skills", "dispatch", "usage"))
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	return cmd.Run()
}

// UsageJSON is what the usage script knows, for the dashboard's usage screen.
func UsageJSON(ctx context.Context) ([]byte, error) {
	exe, err := checkout()
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, filepath.Join(filepath.Dir(exe), "skills", "dispatch", "usage"), "--json")
	cmd.WaitDelay = time.Second // don't wait for an agy left holding the pipe
	return cmd.Output()
}
