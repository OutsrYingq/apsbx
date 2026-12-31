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
		return a.emitUsageError("skill", "subcommand required: 'apsbx skill install' or 'apsbx skill status'")
	}
	sub := args[0]
	subArgs := args[1:]

	switch sub {
	case "install":
		return a.cmdSkillInstall(subArgs)
	case "status":
		return a.cmdSkillStatus(subArgs)
	default:
		return a.emitUsageError("skill", fmt.Sprintf("unknown skill subcommand %q (expected install or status)", sub))
	}
}

func resolveSkillDir(target, explicitDir string) (string, string, error) {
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
		return filepath.Join(home, ".agents", "skills", "apsbx"), "agents", nil
	case "codex":
		return filepath.Join(home, ".codex", "skills", "apsbx"), "codex", nil
	case "omp":
		return filepath.Join(home, ".omp", "agent", "skills", "apsbx"), "omp", nil
	case "pi":
		return filepath.Join(home, ".pi", "agent", "skills", "apsbx"), "pi", nil
	case "claude":
		return filepath.Join(home, ".claude", "skills", "apsbx"), "claude", nil
	default:
		return "", "", fmt.Errorf("unknown --target %q: expected agents, codex, omp, pi, or claude", target)
	}
}

func (a *App) cmdSkillInstall(args []string) int {
	var (
		target    string
		targetDir string
		overwrite bool
	)
	fsFlags := a.newSubFlagSet("skill install", nil)
	fsFlags.StringVar(&target, "target", "", "Host agent target: agents (default) | codex | omp | pi | claude")
	fsFlags.StringVar(&targetDir, "dir", "", "Custom target skill directory (overrides --target)")
	fsFlags.BoolVar(&overwrite, "overwrite", false, "Overwrite existing differing files in target directory")

	if ok, code := a.parseSubFlags("skill", fsFlags, args, false); !ok {
		return code
	}
	resolvedDir, resolvedTarget, err := resolveSkillDir(target, targetDir)
	if err != nil {
		return a.emitUsageError("skill", err.Error())
	}
	targetDir = resolvedDir

	embeddedFiles, err := collectEmbeddedSkillFiles()
	if err != nil {
		return a.emitError("skill", err, errorHint{})
	}

	// Pre-check conflicts before writing anything.
	if !overwrite {
		for rel, content := range embeddedFiles {
			dst := filepath.Join(targetDir, filepath.FromSlash(rel))
			existing, err := os.ReadFile(dst)
			if err == nil && !bytes.Equal(existing, content) {
				return a.emitError("skill", fmt.Errorf("%w: %s differs from embedded skill (pass --overwrite to update)", apclient.ErrLocalExists, dst), errorHint{})
			}
		}
	}

	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		return a.emitError("skill", err, errorHint{})
	}

	written := []string{}
	unchanged := []string{}
	keys := sortedMapKeys(embeddedFiles)
	for _, rel := range keys {
		content := embeddedFiles[rel]
		dst := filepath.Join(targetDir, filepath.FromSlash(rel))
		if existing, err := os.ReadFile(dst); err == nil && bytes.Equal(existing, content) {
			unchanged = append(unchanged, rel)
			continue
		}
		if err := writeBytesAtomic(dst, content, true); err != nil {
			return a.emitError("skill", err, errorHint{})
		}
		written = append(written, rel)
	}

	return a.emitSuccess(map[string]any{
		"ok":        true,
		"op":        "skill_install",
		"version":   Version,
		"target":    resolvedTarget,
		"dir":       targetDir,
		"written":   written,
		"unchanged": unchanged,
	})
}

func (a *App) cmdSkillStatus(args []string) int {
	var (
		target    string
		targetDir string
	)
	fsFlags := a.newSubFlagSet("skill status", nil)
	fsFlags.StringVar(&target, "target", "", "Host agent target: agents (default) | codex | omp | pi | claude")
	fsFlags.StringVar(&targetDir, "dir", "", "Custom target skill directory (overrides --target)")

	if ok, code := a.parseSubFlags("skill", fsFlags, args, false); !ok {
		return code
	}
	resolvedDir, resolvedTarget, err := resolveSkillDir(target, targetDir)
	if err != nil {
		return a.emitUsageError("skill", err.Error())
	}
	targetDir = resolvedDir

	embeddedFiles, err := collectEmbeddedSkillFiles()
	if err != nil {
		return a.emitError("skill", err, errorHint{})
	}

	matched := []string{}
	missing := []string{}
	modified := []string{}
	for _, rel := range sortedMapKeys(embeddedFiles) {
		dst := filepath.Join(targetDir, filepath.FromSlash(rel))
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

	return a.emitSuccess(map[string]any{
		"ok":        true,
		"op":        "skill_status",
		"version":   Version,
		"target":    resolvedTarget,
		"dir":       targetDir,
		"installed": len(missing) == 0 && len(modified) == 0,
		"matched":   matched,
		"missing":   missing,
		"modified":  modified,
	})
}

func collectEmbeddedSkillFiles() (map[string][]byte, error) {
	out := map[string][]byte{}
	err := fs.WalkDir(skills.FS, "apsbx", func(p string, d fs.DirEntry, err error) error {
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
		rel := strings.TrimPrefix(p, "apsbx/")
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
