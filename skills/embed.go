package skills

import "embed"

//go:embed all:apsbx
var FS embed.FS

// LegacySkillNames are deprecated top-level skill directories from older multi-skill installs.
// They are detected during `apsbx skill status` / `install` and only removed when --prune-legacy is passed.
var LegacySkillNames = []string{
	"apsbx-setup",
	"apsbx-remote-agent",
	"apsbx-recover",
}

// SkillName is the single unified abstraction-layer skill directory name.
const SkillName = "apsbx"
