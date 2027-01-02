package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/OutsrYingq/apsbx/internal/apclient"
	"github.com/OutsrYingq/apsbx/skills"
)

func (a *App) cmdSkill(_ context.Context, args []string) int {
	if len(args) == 0 {
		return a.emitUsageError("skill", "subcommand required: 'apsbx skill list', 'apsbx skill install', or 'apsbx skill status'")
	}
	sub := args[0]
	subArgs := args[1:]

	switch sub {
	case "list":
		return a.cmdSkillList(subArgs)
	case "install":
		return a.cmdSkillInstall(subArgs)
	case "status":
		return a.cmdSkillStatus(subArgs)
	default:
		return a.emitUsageError("skill", fmt.Sprintf("unknown skill subcommand %q (expected list, install, or status)", sub))
	}
}

func resolveSkillRoot(target, explicitDir string) (string, string, error) {
	target = strings.TrimSpace(strings.ToLower(target))
	explicitDir = strings.TrimSpace(explicitDir)
	if target != "" && explicitDir != "" {
		return "", "", errors.New("cannot specify both --target and --dir")
	}
	if explicitDir != "" {
		return explicitDir, "custom", nil
	}
	if target == "" {
		target = "agents"
	}
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return "", "", errors.New("cannot determine user home directory; pass --dir explicitly")
	}
	switch target {
	case "agents":
		return filepath.Join(home, ".agents", "skills"), "agents", nil
	case "codex":
		return filepath.Join(home, ".codex", "skills"), "codex", nil
	case "omp":
		return filepath.Join(home, ".omp", "agent", "skills"), "omp", nil
	case "pi":
		return filepath.Join(home, ".pi", "agent", "skills"), "pi", nil
	case "claude":
		return filepath.Join(home, ".claude", "skills"), "claude", nil
	default:
		return "", "", fmt.Errorf("unknown --target %q: expected agents, codex, omp, pi, or claude", target)
	}
}

func detectLegacySkills(rootDir string) []string {
	found := []string{}
	for _, name := range skills.LegacySkillNames {
		p := filepath.Join(rootDir, name)
		if info, err := os.Stat(p); err == nil && info.IsDir() {
			found = append(found, name)
		}
	}
	return found
}

func (a *App) cmdSkillList(args []string) int {
	fsFlags := a.newSubFlagSet("skill list", nil)
	if ok, code := a.parseSubFlags("skill", fsFlags, args, false); !ok {
		return code
	}
	files, err := collectEmbeddedSkillFiles()
	if err != nil {
		return a.emitError("skill", err, errorHint{})
	}
	return a.emitSuccess(map[string]any{
		"ok":      true,
		"op":      "skill_list",
		"version": Version,
		"skill":   skills.SkillName,
		"summary": "Unified AP Sandbox abstraction-layer Skill: recon, consultative proposal/battle, and full-loop execution (remote Agent, direct exec, setup, recovery).",
		"files":   sortedMapKeys(files),
		"count":   len(files),
	})
}

func (a *App) cmdSkillInstall(args []string) int {
	var (
		target      string
		targetDir   string
		overwrite   bool
		pruneLegacy bool
	)
	fsFlags := a.newSubFlagSet("skill install", nil)
	fsFlags.StringVar(&target, "target", "", "Host agent target: agents (default) | codex | omp | pi | claude")
	fsFlags.StringVar(&targetDir, "dir", "", "Custom host skills root directory (overrides --target)")
	fsFlags.BoolVar(&overwrite, "overwrite", false, "Overwrite existing differing files inside <root>/apsbx")
	fsFlags.BoolVar(&pruneLegacy, "prune-legacy", false, "Remove deprecated split skill folders (apsbx-setup, apsbx-remote-agent, apsbx-recover) from <root>")

	if ok, code := a.parseSubFlags("skill", fsFlags, args, false); !ok {
		return code
	}
	rootDir, resolvedTarget, err := resolveSkillRoot(target, targetDir)
	if err != nil {
		return a.emitUsageError("skill", err.Error())
	}

	embeddedFiles, err := collectEmbeddedSkillFiles()
	if err != nil {
		return a.emitError("skill", err, errorHint{})
	}

	skillDir := filepath.Join(rootDir, skills.SkillName)
	if !overwrite {
		for rel, content := range embeddedFiles {
			dst := filepath.Join(skillDir, filepath.FromSlash(rel))
			existing, err := os.ReadFile(dst)
			if err == nil && !bytes.Equal(existing, content) {
				return a.emitError("skill", fmt.Errorf("%w: %s differs from embedded skill (pass --overwrite to update)", apclient.ErrLocalExists, dst), errorHint{})
			}
		}
	}

	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		return a.emitError("skill", err, errorHint{})
	}

	written := []string{}
	unchanged := []string{}
	for _, rel := range sortedMapKeys(embeddedFiles) {
		content := embeddedFiles[rel]
		dst := filepath.Join(skillDir, filepath.FromSlash(rel))
		if existing, err := os.ReadFile(dst); err == nil && bytes.Equal(existing, content) {
			unchanged = append(unchanged, rel)
			continue
		}
		if err := writeBytesAtomic(dst, content, overwrite); err != nil {
			return a.emitError("skill", err, errorHint{})
		}
		written = append(written, rel)
	}

	prunedLegacy := []string{}
	legacyFound := detectLegacySkills(rootDir)
	if pruneLegacy && len(legacyFound) > 0 {
		for _, name := range legacyFound {
			if err := os.RemoveAll(filepath.Join(rootDir, name)); err != nil {
				return a.emitError("skill", fmt.Errorf("prune legacy skill %q: %w", name, err), errorHint{})
			}
			prunedLegacy = append(prunedLegacy, name)
		}
		legacyFound = []string{}
	}

	out := map[string]any{
		"ok":                   true,
		"op":                   "skill_install",
		"version":              Version,
		"target":               resolvedTarget,
		"rootDir":              rootDir,
		"dir":                  skillDir,
		"written":              written,
		"unchanged":            unchanged,
		"legacySkillsDetected": legacyFound,
		"prunedLegacy":         prunedLegacy,
	}
	if len(legacyFound) > 0 {
		out["hint"] = "Deprecated split skill directories detected; re-run with --prune-legacy to avoid duplicate skill loading."
	}
	return a.emitSuccess(out)
}

func (a *App) cmdSkillStatus(args []string) int {
	var (
		target    string
		targetDir string
	)
	fsFlags := a.newSubFlagSet("skill status", nil)
	fsFlags.StringVar(&target, "target", "", "Host agent target: agents (default) | codex | omp | pi | claude")
	fsFlags.StringVar(&targetDir, "dir", "", "Custom host skills root directory (overrides --target)")

	if ok, code := a.parseSubFlags("skill", fsFlags, args, false); !ok {
		return code
	}
	rootDir, resolvedTarget, err := resolveSkillRoot(target, targetDir)
	if err != nil {
		return a.emitUsageError("skill", err.Error())
	}

	embeddedFiles, err := collectEmbeddedSkillFiles()
	if err != nil {
		return a.emitError("skill", err, errorHint{})
	}

	skillDir := filepath.Join(rootDir, skills.SkillName)
	matched := []string{}
	missing := []string{}
	modified := []string{}
	for _, rel := range sortedMapKeys(embeddedFiles) {
		dst := filepath.Join(skillDir, filepath.FromSlash(rel))
		existing, err := os.ReadFile(dst)
		if errors.Is(err, os.ErrNotExist) {
			missing = append(missing, rel)
			continue
		}
		if err != nil || !bytes.Equal(existing, embeddedFiles[rel]) {
			modified = append(modified, rel)
			continue
		}
		matched = append(matched, rel)
	}

	legacyFound := detectLegacySkills(rootDir)
	out := map[string]any{
		"ok":                   true,
		"op":                   "skill_status",
		"version":              Version,
		"target":               resolvedTarget,
		"rootDir":              rootDir,
		"dir":                  skillDir,
		"installed":            len(missing) == 0 && len(modified) == 0,
		"matched":              matched,
		"missing":              missing,
		"modified":             modified,
		"legacySkillsDetected": legacyFound,
	}
	if len(legacyFound) > 0 {
		out["hint"] = "Deprecated split skill directories detected; run 'apsbx skill install --overwrite --prune-legacy' to clean them up."
	}
	return a.emitSuccess(out)
}

func collectEmbeddedSkillFiles() (map[string][]byte, error) {
	out := map[string][]byte{}
	err := fs.WalkDir(skills.FS, skills.SkillName, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		raw, err := skills.FS.ReadFile(p)
		if err != nil {
			return err
		}
		rel := strings.TrimPrefix(p, skills.SkillName+"/")
		out[rel] = raw
		return nil
	})
	return out, err
}

func sortedMapKeys(m map[string][]byte) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
