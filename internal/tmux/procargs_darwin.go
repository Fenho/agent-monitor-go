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
