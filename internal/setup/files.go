package setup

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

type installer struct {
	yes, dry bool
	input    *bufio.Scanner
	out      io.Writer
	errors   []error
	seen     map[string]bool
	bin      string
	changes  int
}

func (s *installer) skip(path string, err error) {
	e := fmt.Errorf("skipping %s: %w", path, err)
	fmt.Fprintln(s.out, e)
	s.errors = append(s.errors, e)
}

func (s *installer) approve(desc string) bool {
	fmt.Fprintln(s.out, desc)
	if s.dry {
		return false
	}
	if s.yes {
		return true
	}
	fmt.Fprint(s.out, "Apply? [y/N] ")
	return s.input.Scan() && strings.EqualFold(strings.TrimSpace(s.input.Text()), "y")
}

type edit func(string) (string, error)

func (s *installer) file(path string, modify edit) {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
	}
	if s.seen[path] {
		return
	}
	s.seen[path] = true
	info, err := os.Lstat(path)
	exists := err == nil
	if err != nil && !os.IsNotExist(err) {
		s.skip(path, err)
		return
	}
	var old []byte
	mode := os.FileMode(0600)
	if exists {
		if !info.Mode().IsRegular() {
			s.skip(path, errors.New("expected a regular file"))
			return
		}
		mode = info.Mode().Perm()
		old, err = os.ReadFile(path)
		if err != nil {
			s.skip(path, err)
			return
		}
	}
	next, err := modify(string(old))
	if err != nil {
		s.skip(path, err)
		return
	}
	if next == string(old) {
		return
	}
	desc := "Create " + path + "\n" + next
	if exists {
		if s.yes && !s.dry {
			desc = "Update " + path
		} else {
			source := path
			// Normalize compact JSON before diffing so unrelated credentials stay private.
			if json.Valid(old) && json.Valid([]byte(next)) {
				dec := json.NewDecoder(strings.NewReader(string(old)))
				dec.UseNumber()
				var v any
				if e := dec.Decode(&v); e != nil {
					s.skip(path, e)
					return
				}
				normalized, _ := json.MarshalIndent(v, "", "  ")
				dir, e := os.MkdirTemp("", "preview")
				if e != nil {
					s.skip(path, e)
					return
				}
				defer os.RemoveAll(dir)
				source = filepath.Join(dir, "old")
				if e = os.WriteFile(source, append(normalized, 10), 0600); e != nil {
					s.skip(path, e)
					return
				}
			}
			cmd := exec.Command("diff", "-U0", source, "-")
			cmd.Stdin = strings.NewReader(next)
			diff, err := cmd.Output()
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != 1 {
				s.skip(path, fmt.Errorf("could not preview changes: %v", err))
				return
			}
			desc = strings.Replace(string(diff), source, path, 1)
		}
	}
	if !s.approve(desc) {
		return
	}
	if !exists {
		if _, e := os.Lstat(path); !os.IsNotExist(e) {
			s.skip(path, errors.New("created during setup"))
			return
		}
	}
	if exists {
		current, err := os.ReadFile(path)
		if err != nil || string(current) != string(old) {
			s.skip(path, errors.New("changed during setup"))
			return
		}
		if err := backup(path, old); err != nil {
			s.skip(path, err)
			return
		}
	}
	err = replace(path, func(tmp string) error { return os.WriteFile(tmp, []byte(next), mode) })
	if err != nil {
		s.skip(path, err)
		return
	}
	s.changes++
}

func backup(path string, data []byte) error {
	f, err := os.OpenFile(path+".bak", os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if os.IsExist(err) {
		if st, e := os.Lstat(path + ".bak"); e == nil && st.Mode().IsRegular() {
			return nil
		}
	}
	if err != nil {
		return err
	}
	_, writeErr := f.Write(data)
	if err := errors.Join(writeErr, f.Close()); err != nil {
		os.Remove(f.Name())
		return err
	}
	return nil
}

// Rename on the target filesystem. Readers never see a half-written file or missing link.
func replace(path string, create func(string) error) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(dir, ".agent-monitor-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	file := filepath.Join(tmp, "new")
	if err := create(file); err != nil {
		return err
	}
	return os.Rename(file, path)
}

func (s *installer) link(path, target string) {
	if s.seen[path] {
		return
	}
	s.seen[path] = true
	old, err := os.Readlink(path)
	if err == nil && old == target {
		return
	}
	if err != nil && !os.IsNotExist(err) {
		s.skip(path, errors.New("move the existing file or directory aside before linking"))
		return
	}
	if !s.approve("Link " + path + " -> " + target) {
		return
	}
	if now, e := os.Readlink(path); now != old || (e != nil && !os.IsNotExist(e)) {
		s.skip(path, errors.New("changed during setup"))
		return
	}
	if old != "" {
		if err := os.Symlink(old, path+".bak"); err != nil {
			if _, e := os.Readlink(path + ".bak"); e != nil {
				s.skip(path, err)
				return
			}
		}
	}
	if err := replace(path, func(tmp string) error { return os.Symlink(target, tmp) }); err != nil {
		s.skip(path, err)
		return
	}
	s.changes++
}
