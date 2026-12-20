package tmux

import (
	"bytes"
	"encoding/binary"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// argvOf is pid's argv exactly, from kern.procargs2 (argc, exec path, NULs,
// then argv), else cmdline split on spaces.
var argvOf = func(pid, cmdline string) []string {
	n, _ := strconv.Atoi(pid)
	if b, err := unix.SysctlRaw("kern.procargs2", n); err == nil && len(b) > 4 {
		argc := int(binary.LittleEndian.Uint32(b))
		if i := bytes.IndexByte(b[4:], 0); i >= 0 && argc > 0 {
			args := strings.Split(string(bytes.TrimLeft(b[4+i:], "\x00")), "\x00")
			if len(args) >= argc {
				return args[:argc]
			}
		}
	}
	return strings.Fields(cmdline)
}

// Read only the environment following argc arguments. Never return raw
// procargs, even on malformed input.
func resumeToken(pid int) []byte {
	b, err := unix.SysctlRaw("kern.procargs2", pid)
	if err != nil || len(b) < 5 {
		return nil
	}
	defer clear(b)
	argc := binary.LittleEndian.Uint32(b)
	_, rest, ok := bytes.Cut(b[4:], []byte{0})
	if !ok || argc == 0 {
		return nil
	}
	rest = bytes.TrimLeft(rest, "\x00")
	for range argc {
		_, rest, ok = bytes.Cut(rest, []byte{0})
		if !ok {
			return nil
		}
	}
	for len(rest) > 0 {
		var field []byte
		field, rest, ok = bytes.Cut(rest, []byte{0})
		if !ok || len(field) == 0 {
			break
		}
		if value, found := bytes.CutPrefix(field, []byte("OSC7577_TOKEN=")); found {
			return bytes.Clone(value)
		}
	}
	return nil
}

func foregroundIdentity(pid int) (identity, bool) {
	p, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil || p == nil || int(p.Proc.P_pid) != pid || p.Eproc.Tdev < 0 || p.Eproc.Pgid <= 0 || p.Eproc.Pgid != p.Eproc.Tpgid {
		return identity{}, false
	}
	return identity{pid, p.Proc.P_starttime.Nano(), int64(p.Eproc.Tdev), unix.ByteSliceToString(p.Proc.P_comm[:])}, true
}
