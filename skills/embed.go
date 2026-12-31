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
		Name:        "apsbx-remote-agent",
		Summary:     "Run a coding Agent (Codex / OMP / Pi) inside AP Sandbox: gateway-only / internet-gateway / internet modes, diff baselines, long runs, multi-round resume, and verified delivery.",
		Recommended: true,
	},
	{
		Name:        "apsbx",
		Summary:     "Run direct builds, tool installs, tests, and offline verification inside AP Sandbox without an in-sandbox Agent.",
		Recommended: true,
	},
	{
		Name:        "apsbx-setup",
		Summary:     "Zero-friction onboarding: configure URL/token/profile/CA, diagnose capabilities, run 10s smoke test, and draft admin requests.",
		Recommended: true,
	},
	{
		Name:        "apsbx-recover",
		Summary:     "Incident recovery: lost receipts (exit 10), slow upload drops, writeFenced convergence, output rescue before TTL, and safe cleanup.",
		Recommended: true,
	},
}
