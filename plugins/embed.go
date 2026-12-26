package plugins

import "embed"

// AntigravityFS embeds the portable Antigravity plugin bundle located under
// plugins/antigravity/ so `harness2 install antigravity` installs the full
// plugin (manifest, skills, rules, README, and logo) offline.
//
//go:embed antigravity/plugin.json antigravity/README.md antigravity/mcp_config.json antigravity/assets/logo.jpg antigravity/rules/AGENTS.md antigravity/skills/harness2/SKILL.md antigravity/skills/harness2-evolve/SKILL.md
var AntigravityFS embed.FS
