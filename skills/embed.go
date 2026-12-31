package skills

import "embed"

//go:embed all:apsbx all:apsbx-setup all:apsbx-remote-agent all:apsbx-recover
var FS embed.FS

// SkillMeta describes one embedded skill in the apsbx skill pack.
type SkillMeta struct {
	Name        string `json:"name"`
	Summary     string `json:"summary"`
	Recommended bool   `json:"recommended"`
}

// Catalog lists all embedded skills in installation order.
var Catalog = []SkillMeta{
	{
		Name:        "apsbx",
		Summary:     "Core daily workflow: run isolated Linux builds, tests, tool installs, and offline verification via local Agent + apsbx.",
		Recommended: true,
	},
	{
		Name:        "apsbx-setup",
		Summary:     "Zero-friction onboarding: configure URL/token/profile/CA, diagnose capabilities, run 10s smoke test, and draft admin requests.",
		Recommended: true,
	},
	{
		Name:        "apsbx-remote-agent",
		Summary:     "Nested Agents inside AP Sandbox (Codex / OMP / Pi): gateway permissions, tool vs agent exec split, output verification, and none re-test.",
		Recommended: true,
	},
	{
		Name:        "apsbx-recover",
		Summary:     "Incident recovery: lost receipts (exit 10), slow upload drops, writeFenced convergence, output rescue before TTL, and safe cleanup.",
		Recommended: true,
	},
}
