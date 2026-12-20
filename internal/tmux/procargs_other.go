//go:build !darwin

package tmux

import "strings"

// argvOf is cmdline split on spaces (exact argv is read only on macOS).
var argvOf = func(_, cmdline string) []string { return strings.Fields(cmdline) }

func resumeToken(int) []byte                  { return nil }
func foregroundIdentity(int) (identity, bool) { return identity{}, false }
