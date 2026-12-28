// Package skills embeds the skill text that worker prompts also carry.
package skills

import _ "embed"

// Decisions says which choices are the user's. It is the only definition.
//
//go:embed dispatch/decisions.md
var Decisions string
