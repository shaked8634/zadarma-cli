// Package zadarma embeds documentation distributed with the CLI.
package zadarma

import _ "embed"

// AgentSkill is the canonical standalone agent documentation.
//
//go:embed SKILL.md
var AgentSkill string
