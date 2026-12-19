package setup

import (
	"bufio"
	"cmp"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

const role = `<!-- agent-monitor begin -->
## Your role: orchestrator or not

Before your first task and after context compaction run ` + "\x60agent-monitor role\x60" + `.
Skip this for a one-off question or review. Outside tmux and Rex assume no role.
If orchestrator, load the dispatch skill. Plan, run council, present a one-screen
brief and get user approval, then dispatch a worker. Only implement yourself
when explicitly asked to. This overrides a project's implementation workflow.
Workers, standing agents and agents without a role work as usual.
<!-- agent-monitor end -->
`

func instructions(old string) (string, error) {
	if strings.Contains(old, "<!-- agent-monitor") {
		return marked(old, role, "<!-- agent-monitor begin -->", "<!-- agent-monitor end -->")
	}
	heading := regexp.MustCompile("(?m)^## Your role: orchestrator or not[ \\t]*$")
	if loc := heading.FindStringIndex(old); loc != nil {
		rest := old[loc[1]:]
		end := regexp.MustCompile("(?m)^#{1,2} ").FindStringIndex(rest)
		if end == nil {
			return old[:loc[0]] + role, nil
		}
		return old[:loc[0]] + role + "\n" + rest[end[0]:], nil
	}
	return appendBlock(old, role), nil
}

func marked(old, block, start, end string) (string, error) {
	i, j := strings.Index(old, start), strings.Index(old, end)
	if i < 0 || j < i || strings.Count(old, start) != 1 || strings.Count(old, end) != 1 {
		return "", errors.New("malformed agent-monitor markers")
	}
	return old[:i] + strings.TrimSuffix(block, "\n") + old[j+len(end):], nil
}

func Run(args []string, in io.Reader, out io.Writer) error {
	s := installer{input: bufio.NewScanner(in), out: out, seen: map[string]bool{}}
	flags := flag.NewFlagSet("setup", flag.ContinueOnError)
	flags.BoolVar(&s.yes, "yes", false, "accept file changes")
	flags.BoolVar(&s.dry, "dry-run", false, "only preview changes")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("unexpected setup arguments")
	}
	exe, err := checkout()
	if err != nil {
		return err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	if !regexp.MustCompile(`^/[A-Za-z0-9_./-]+$`).MatchString(home) {
		return errors.New("setup needs a shell-safe absolute HOME without spaces")
	}
	s.install(home, exe)
	fmt.Fprintln(out, s.changes, "files changed")
	return errors.Join(s.errors...)
}

func (s *installer) install(home, exe string) {
	join := filepath.Join
	s.bin = join(home, ".local/bin/agent-monitor")
	s.link(s.bin, exe)
	check := exec.Command("/bin/sh", "-c", "command -v agent-monitor")
	check.Dir = "/"
	if path, _ := check.Output(); strings.TrimSpace(string(path)) != s.bin {
		fmt.Fprintln(s.out, `Add export PATH="$HOME/.local/bin:$PATH" to your shell startup file and open a new shell.`)
	}
	for name, note := range map[string]string{"models": "Subscriptions, worker models, effort and council choices.", "rules": "Extra orchestrator rules.", "projects/example": "Replace this line with the canonical path from agent-monitor project and use its filename. Add workflow notes and a council seat."} {
		s.file(join(configDir(), name+".md"), func(old string) (string, error) {
			if old != "" {
				return old, nil
			}
			return "<!-- " + note + " -->\n", nil
		})
	}
	shared := join(home, ".agents/skills")
	cmds := commands(s.bin, join(shared, "council/ask"))
	for _, cli := range []string{"codex", "claude", "agy"} {
		if _, err := exec.LookPath(cli); err != nil {
			continue
		}
		var skills, guide string
		switch cli {
		case "claude":
			dir := cmp.Or(os.Getenv("CLAUDE_CONFIG_DIR"), join(home, ".claude"))
			skills, guide = join(dir, "skills"), join(dir, "CLAUDE.md")
			s.file(join(dir, "settings.json"), s.hooks(cli))
			if data, _ := os.ReadFile(guide); regexp.MustCompile(`(?m)^@~/.agents/AGENTS\.md\s*$`).Match(data) {
				guide = join(home, ".agents/AGENTS.md")
			}
		case "agy":
			dir := cmp.Or(os.Getenv("ANTIGRAVITY_CLI_DIR"), join(home, ".gemini/antigravity-cli"))
			skills, guide = join(dir, "skills"), join(home, ".gemini/GEMINI.md")
			s.file(join(home, ".gemini/config/hooks.json"), s.hooks(cli))
			s.file(join(dir, "settings.json"), agyRules(cmds))
		case "codex":
			dir := cmp.Or(os.Getenv("CODEX_HOME"), join(home, ".codex"))
			skills, guide = shared, join(dir, "AGENTS.md")
			s.file(join(dir, "hooks.json"), s.hooks(cli))
			s.file(join(dir, "config.toml"), title)
			rules := join(dir, "rules")
			s.file(join(rules, "agent-monitor.rules"), codexRules(rules, cmds))
			fmt.Fprintln(s.out, "Codex: trust the commands in /hooks, then start a session in tmux.")
			verified := false
			if pane := os.Getenv("TMUX_PANE"); pane != "" && os.Getenv("TMUX") != "" {
				value, e := exec.Command("tmux", "display-message", "-p", "-t", pane, "#{@agent-monitor-codex-session}").Output()
				verified = e == nil && len(strings.Fields(string(value))) == 2
			}
			if verified {
				fmt.Fprintln(s.out, "Found a previous Codex SessionStart event for this pane.")
			} else {
				fmt.Fprintln(s.out, "Codex hook delivery unverified.")
			}
		}
		s.file(guide, instructions)
		for _, name := range []string{"dispatch", "council"} {
			target := join(filepath.Dir(exe), "skills", name)
			s.link(join(shared, name), target)
			s.link(join(skills, name), target)
		}
	}
	if _, err := exec.LookPath("tmux"); err == nil {
		s.tmux(home)
	}
}
