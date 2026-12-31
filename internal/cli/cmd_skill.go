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

func resolveSelectedSkills(raw string) ([]string, error) {
	valid := map[string]bool{}
	all := make([]string, 0, len(skills.Catalog))
	for _, meta := range skills.Catalog {
		valid[meta.Name] = true
		all = append(all, meta.Name)
	}
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.EqualFold(raw, "all") {
		return all, nil
	}
	parts := strings.Split(raw, ",")
	seen := map[string]bool{}
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		name := strings.TrimSpace(p)
		if name == "" {
			continue
		}
		if !valid[name] {
			return nil, fmt.Errorf("unknown skill %q (available: %s)", name, strings.Join(all, ", "))
		}
		if !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no valid skills specified (available: %s)", strings.Join(all, ", "))
	}
	return out, nil
}

func (a *App) cmdSkillList(args []string) int {
	fsFlags := a.newSubFlagSet("skill list", nil)
	if ok, code := a.parseSubFlags("skill", fsFlags, args, false); !ok {
		return code
	}
	items := make([]map[string]any, 0, len(skills.Catalog))
	for _, meta := range skills.Catalog {
		files, err := collectEmbeddedSkillFiles(meta.Name)
		if err != nil {
			return a.emitError("skill", err, errorHint{})
		}
		items = append(items, map[string]any{
			"name":        meta.Name,
			"summary":     meta.Summary,
			"recommended": meta.Recommended,
			"files":       sortedMapKeys(files),
		})
	}
	return a.emitSuccess(map[string]any{
		"ok":      true,
		"op":      "skill_list",
		"version": Version,
		"items":   items,
		"count":   len(items),
	})
}

func (a *App) cmdSkillInstall(args []string) int {
	var (
		target      string
		targetDir   string
		skillsParam string
		overwrite   bool
	)
	fsFlags := a.newSubFlagSet("skill install", nil)
	fsFlags.StringVar(&target, "target", "", "Host agent target: agents (default) | codex | omp | pi | claude")
	fsFlags.StringVar(&targetDir, "dir", "", "Custom host skills root directory (overrides --target)")
	fsFlags.StringVar(&skillsParam, "skills", "all", "Comma-separated skills to install (default: all)")
	fsFlags.BoolVar(&overwrite, "overwrite", false, "Overwrite existing differing files in target directories")

	if ok, code := a.parseSubFlags("skill", fsFlags, args, false); !ok {
		return code
	}
	rootDir, resolvedTarget, err := resolveSkillRoot(target, targetDir)
	if err != nil {
		return a.emitUsageError("skill", err.Error())
	}
	selected, err := resolveSelectedSkills(skillsParam)
	if err != nil {
		return a.emitUsageError("skill", err.Error())
	}

	// Collect all files across selected skills and pre-check overwrite conflicts before writing anything.
	allFiles := make(map[string]map[string][]byte, len(selected))
	for _, name := range selected {
		files, err := collectEmbeddedSkillFiles(name)
		if err != nil {
			return a.emitError("skill", err, errorHint{})
		}
		allFiles[name] = files
		if !overwrite {
			skillDir := filepath.Join(rootDir, name)
			for rel, content := range files {
				dst := filepath.Join(skillDir, filepath.FromSlash(rel))
				existing, err := os.ReadFile(dst)
				if err == nil && !bytes.Equal(existing, content) {
					return a.emitError("skill", fmt.Errorf("%w: %s differs from embedded skill %q (pass --overwrite to update)", apclient.ErrLocalExists, dst, name), errorHint{})
				}
			}
		}
	}

	written := []string{}
	unchanged := []string{}
	installedDirs := map[string]string{}

	for _, name := range selected {
		skillDir := filepath.Join(rootDir, name)
		if err := os.MkdirAll(skillDir, 0o755); err != nil {
			return a.emitError("skill", err, errorHint{})
		}
		installedDirs[name] = skillDir
		files := allFiles[name]
		for _, rel := range sortedMapKeys(files) {
			content := files[rel]
			dst := filepath.Join(skillDir, filepath.FromSlash(rel))
			displayRel := name + "/" + rel
			if existing, err := os.ReadFile(dst); err == nil && bytes.Equal(existing, content) {
				unchanged = append(unchanged, displayRel)
				continue
			}
			if err := writeBytesAtomic(dst, content, true); err != nil {
				return a.emitError("skill", err, errorHint{})
			}
			written = append(written, displayRel)
		}
	}

	return a.emitSuccess(map[string]any{
		"ok":        true,
		"op":        "skill_install",
		"version":   Version,
		"target":    resolvedTarget,
		"rootDir":   rootDir,
		"skills":    selected,
		"dirs":      installedDirs,
		"written":   written,
		"unchanged": unchanged,
	})
}

func (a *App) cmdSkillStatus(args []string) int {
	var (
		target      string
		targetDir   string
		skillsParam string
	)
	fsFlags := a.newSubFlagSet("skill status", nil)
	fsFlags.StringVar(&target, "target", "", "Host agent target: agents (default) | codex | omp | pi | claude")
	fsFlags.StringVar(&targetDir, "dir", "", "Custom host skills root directory (overrides --target)")
	fsFlags.StringVar(&skillsParam, "skills", "all", "Comma-separated skills to inspect (default: all)")

	if ok, code := a.parseSubFlags("skill", fsFlags, args, false); !ok {
		return code
	}
	rootDir, resolvedTarget, err := resolveSkillRoot(target, targetDir)
	if err != nil {
		return a.emitUsageError("skill", err.Error())
	}
	selected, err := resolveSelectedSkills(skillsParam)
	if err != nil {
		return a.emitUsageError("skill", err.Error())
	}

	allInstalled := true
	perSkill := make([]map[string]any, 0, len(selected))
	for _, name := range selected {
		files, err := collectEmbeddedSkillFiles(name)
		if err != nil {
			return a.emitError("skill", err, errorHint{})
		}
		skillDir := filepath.Join(rootDir, name)
		matched := []string{}
		missing := []string{}
		modified := []string{}
		for _, rel := range sortedMapKeys(files) {
			dst := filepath.Join(skillDir, filepath.FromSlash(rel))
			existing, err := os.ReadFile(dst)
			if errors.Is(err, os.ErrNotExist) {
				missing = append(missing, rel)
				continue
			}
			if err != nil || !bytes.Equal(existing, files[rel]) {
				modified = append(modified, rel)
				continue
			}
			matched = append(matched, rel)
		}
		okOne := len(missing) == 0 && len(modified) == 0
		if !okOne {
			allInstalled = false
		}
		perSkill = append(perSkill, map[string]any{
			"name":      name,
			"dir":       skillDir,
			"installed": okOne,
			"matched":   matched,
			"missing":   missing,
			"modified":  modified,
		})
	}

	return a.emitSuccess(map[string]any{
		"ok":        true,
		"op":        "skill_status",
		"version":   Version,
		"target":    resolvedTarget,
		"rootDir":   rootDir,
		"installed": allInstalled,
		"skills":    perSkill,
	})
}

func collectEmbeddedSkillFiles(skillName string) (map[string][]byte, error) {
	out := map[string][]byte{}
	err := fs.WalkDir(skills.FS, skillName, func(p string, d fs.DirEntry, err error) error {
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
		rel := strings.TrimPrefix(p, skillName+"/")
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
