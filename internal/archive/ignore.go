package archive

import (
	"bufio"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// DefaultHardExcludeDirs are directories excluded by default from directory uploads.
var DefaultHardExcludeDirs = map[string]string{
	".git":         "default:vcs",
	".ssh":         "default:secret",
	"node_modules": "default:cache",
	".venv":        "default:cache",
	"venv":         "default:cache",
	"__pycache__":  "default:cache",
}

// DefaultSafeEnvExamples are template env files that are NOT excluded by the .env.* secret rule.
var DefaultSafeEnvExamples = map[string]bool{
	".env.example":  true,
	".env.sample":   true,
	".env.template": true,
}

type gitignoreRule struct {
	baseDir  string // POSIX relative dir containing the .gitignore ("" for root)
	pattern  string
	dirOnly  bool
	anchored bool
	negated  bool
}

// Matcher decides whether a relative POSIX path should be included or excluded during packing.
type Matcher struct {
	disableDefaults  bool
	disableGitignore bool
	includes         []string
	excludes         []string
	gitRules         map[string][]gitignoreRule // keyed by POSIX relative dir
}

// NewMatcher builds a workspace upload filter.
func NewMatcher(disableDefaults, disableGitignore bool, includes, excludes []string) *Matcher {
	m := &Matcher{
		disableDefaults:  disableDefaults,
		disableGitignore: disableGitignore,
		gitRules:         map[string][]gitignoreRule{},
	}
	for _, inc := range includes {
		if norm := normalizeRelPattern(inc); norm != "" {
			m.includes = append(m.includes, norm)
		}
	}
	for _, exc := range excludes {
		if norm := normalizeRelPattern(exc); norm != "" {
			m.excludes = append(m.excludes, norm)
		}
	}
	return m
}

func normalizeRelPattern(p string) string {
	p = strings.TrimSpace(filepath.ToSlash(p))
	p = strings.TrimPrefix(p, "./")
	p = strings.Trim(p, "/")
	if p == "." {
		return ""
	}
	return p
}

// LoadGitignore reads a .gitignore inside relDir (POSIX relative dir, "" for root).
func (m *Matcher) LoadGitignore(absDir, relDir string) {
	if m.disableGitignore {
		return
	}
	f, err := os.Open(filepath.Join(absDir, ".gitignore"))
	if err != nil {
		return
	}
	defer f.Close()

	var rules []gitignoreRule
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimRight(sc.Text(), "\r\n")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		rule := gitignoreRule{baseDir: relDir}
		if strings.HasPrefix(trimmed, "!") {
			rule.negated = true
			trimmed = strings.TrimPrefix(trimmed, "!")
		}
		if strings.HasSuffix(trimmed, "/") {
			rule.dirOnly = true
			trimmed = strings.TrimSuffix(trimmed, "/")
		}
		if strings.HasPrefix(trimmed, "/") {
			rule.anchored = true
			trimmed = strings.TrimPrefix(trimmed, "/")
		}
		if trimmed == "" {
			continue
		}
		if strings.Contains(trimmed, "/") {
			rule.anchored = true
		}
		rule.pattern = trimmed
		rules = append(rules, rule)
	}
	if len(rules) > 0 {
		m.gitRules[relDir] = rules
	}
}

// HasExplicitIncludeUnder returns true if any --include target equals relPath or lies inside relPath.
func (m *Matcher) HasExplicitIncludeUnder(relPath string) bool {
	for _, inc := range m.includes {
		if inc == relPath || strings.HasPrefix(inc, relPath+"/") {
			return true
		}
	}
	return false
}

func (m *Matcher) isExplicitlyIncluded(relPath string) bool {
	for _, inc := range m.includes {
		if relPath == inc || strings.HasPrefix(relPath, inc+"/") {
			return true
		}
	}
	return false
}

// ShouldExclude returns (excluded, reason) for a POSIX relative path.
func (m *Matcher) ShouldExclude(relPath string, isDir bool) (bool, string) {
	if m.isExplicitlyIncluded(relPath) {
		return false, ""
	}
	// If this is a directory that holds an explicitly included descendant, do not prune it.
	if isDir && m.HasExplicitIncludeUnder(relPath) {
		return false, ""
	}

	base := path.Base(relPath)

	// 1. Explicit user --exclude patterns always take precedence over defaults.
	for _, pat := range m.excludes {
		if matchPattern(pat, relPath, base) {
			return true, "user:exclude"
		}
	}

	// 2. Default hard-excludes (secrets, VCS, dependency caches).
	if !m.disableDefaults {
		if isDir {
			if reason, ok := DefaultHardExcludeDirs[base]; ok {
				return true, reason
			}
		} else {
			if reason := matchDefaultSecretOrJunkFile(base); reason != "" {
				return true, reason
			}
		}
	}

	// 3. .gitignore rules from root down to parent directory.
	if !m.disableGitignore {
		ignored := false
		for _, dir := range ancestorDirs(relPath) {
			for _, rule := range m.gitRules[dir] {
				if rule.dirOnly && !isDir {
					continue
				}
				subPath := relPath
				if dir != "" {
					subPath = strings.TrimPrefix(relPath, dir+"/")
				}
				if matchGitRule(rule, subPath) {
					ignored = !rule.negated
				}
			}
		}
		if ignored {
			return true, "gitignore"
		}
	}

	return false, ""
}

func matchDefaultSecretOrJunkFile(base string) string {
	lower := strings.ToLower(base)
	if lower == ".ds_store" {
		return "default:junk"
	}
	if lower == ".env" || (strings.HasPrefix(lower, ".env.") && !DefaultSafeEnvExamples[lower]) {
		return "default:secret"
	}
	if lower == "id_rsa" || lower == "id_ed25519" {
		return "default:secret"
	}
	for _, ext := range []string{".pem", ".key", ".p12", ".pfx"} {
		if strings.HasSuffix(lower, ext) {
			return "default:secret"
		}
	}
	return ""
}

func ancestorDirs(relPath string) []string {
	dirs := []string{""}
	dir := path.Dir(relPath)
	if dir == "." || dir == "" {
		return dirs
	}
	parts := strings.Split(dir, "/")
	cur := ""
	for _, p := range parts {
		if cur == "" {
			cur = p
		} else {
			cur += "/" + p
		}
		dirs = append(dirs, cur)
	}
	return dirs
}

func matchPattern(pat, relPath, base string) bool {
	if strings.Contains(pat, "/") {
		if relPath == pat || strings.HasPrefix(relPath, pat+"/") {
			return true
		}
		ok, _ := path.Match(pat, relPath)
		return ok
	}
	if base == pat {
		return true
	}
	ok, _ := path.Match(pat, base)
	return ok
}

func matchGitRule(rule gitignoreRule, subPath string) bool {
	pat := rule.pattern
	if strings.HasPrefix(pat, "**/") {
		suffix := strings.TrimPrefix(pat, "**/")
		if subPath == suffix || strings.HasSuffix(subPath, "/"+suffix) {
			return true
		}
		ok, _ := path.Match(suffix, path.Base(subPath))
		return ok
	}
	if strings.HasSuffix(pat, "/**") {
		prefix := strings.TrimSuffix(pat, "/**")
		return subPath == prefix || strings.HasPrefix(subPath, prefix+"/")
	}
	if rule.anchored {
		if subPath == pat || strings.HasPrefix(subPath, pat+"/") {
			return true
		}
		ok, _ := path.Match(pat, subPath)
		return ok
	}
	base := path.Base(subPath)
	if base == pat {
		return true
	}
	ok, _ := path.Match(pat, base)
	return ok
}
