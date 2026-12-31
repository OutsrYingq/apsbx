package journal

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	CurrentVersion = 1
	retentionTTL   = 48 * time.Hour
)

// Record holds minimal non-sensitive recovery metadata persisted BEFORE mutating POST calls.
// It MUST NEVER store bearer tokens, stdin payloads, prompts, env values, or sensitive argv.
type Record struct {
	Version       int    `json:"version"`
	BaseURL       string `json:"baseUrl"`
	CallerID      string `json:"callerId,omitempty"`
	CallerScope   string `json:"callerScope,omitempty"`
	OpType        string `json:"opType"` // create | upload | exec
	Key           string `json:"key"`
	SandboxID     string `json:"sandboxId,omitempty"`
	ExecID        string `json:"execId,omitempty"`
	Target        string `json:"target,omitempty"` // Non-sensitive summary (template, upload dest, exec cwd)
	ContentSHA256 string `json:"contentSha256,omitempty"`
	CreatedAt     string `json:"createdAt"`
	UpdatedAt     string `json:"updatedAt"`
	DeadlineAt    string `json:"deadlineAt,omitempty"`
	LastStatus    string `json:"lastStatus"`
	LastErrorCode string `json:"lastErrorCode,omitempty"`
}

// Store persists per-operation recovery files atomically and isolated per (baseURL, callerScope).
type Store struct {
	rootDir     string
	callerScope string
}

// Open opens (or prepares) the local recovery journal root directory.
func Open(overrideDir string) (*Store, error) {
	dir := strings.TrimSpace(overrideDir)
	if dir == "" {
		dir = strings.TrimSpace(os.Getenv("AP_SANDBOX_STATE_DIR"))
	}
	if dir == "" {
		cacheBase, err := os.UserCacheDir()
		if err != nil || strings.TrimSpace(cacheBase) == "" {
			cacheBase = os.TempDir()
		}
		dir = filepath.Join(cacheBase, "apsbx", "journal")
	}
	return &Store{rootDir: dir}, nil
}

func (s *Store) RootDir() string {
	return s.rootDir
}

// WithCallerScope returns a shallow copy of Store tagged with a non-sensitive caller scope.
func (s *Store) WithCallerScope(scope string) *Store {
	if s == nil {
		return nil
	}
	return &Store{
		rootDir:     s.rootDir,
		callerScope: strings.TrimSpace(scope),
	}
}

// CallerScopeFromToken derives an irreversible, domain-separated local scope tag from a caller token.
// It never embeds or reveals the token itself.
func CallerScopeFromToken(token string) string {
	trimmed := strings.TrimSpace(token)
	if trimmed == "" {
		return ""
	}
	sum := sha256.Sum256([]byte("apsbx-caller-scope-v1\n" + trimmed))
	return "tok_" + hex.EncodeToString(sum[:8])
}

// GenerateKey returns a unique Idempotency-Key matching ^[A-Za-z0-9._:-]{1,128}$.
func GenerateKey(prefix string) (string, error) {
	if prefix == "" {
		prefix = "op"
	}
	var rnd [8]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return "", fmt.Errorf("generate idempotency key: %w", err)
	}
	ts := time.Now().UTC().Format("20060102T150405Z")
	return fmt.Sprintf("%s_%s_%s", prefix, ts, hex.EncodeToString(rnd[:])), nil
}

// ValidateKey checks the AP OpenAPI Idempotency-Key contract:
// ^[A-Za-z0-9._:-]{1,128}$ and not "." or "..".
func ValidateKey(key string) error {
	if len(key) == 0 || len(key) > 128 || key == "." || key == ".." {
		return fmt.Errorf("invalid idempotency key %q", key)
	}
	for i := 0; i < len(key); i++ {
		c := key[i]
		ok := (c >= 'A' && c <= 'Z') ||
			(c >= 'a' && c <= 'z') ||
			(c >= '0' && c <= '9') ||
			c == '.' || c == '_' || c == ':' || c == '-'
		if !ok {
			return fmt.Errorf("invalid idempotency key %q: unsupported character %q", key, c)
		}
	}
	return nil
}

func effectiveScope(rec Record) string {
	if sc := strings.TrimSpace(rec.CallerScope); sc != "" {
		return sc
	}
	return strings.TrimSpace(rec.CallerID)
}

func scopeID(baseURL, callerScope string) string {
	norm := strings.TrimRight(strings.TrimSpace(baseURL), "/") + "\n" + strings.TrimSpace(callerScope)
	sum := sha256.Sum256([]byte(norm))
	return hex.EncodeToString(sum[:8])
}

func dedupKey(rec Record) string {
	if rec.OpType == "create" {
		return rec.OpType + "\n\n" + rec.Key
	}
	return rec.OpType + "\n" + rec.SandboxID + "\n" + rec.Key
}

func fileKey(opType, sandboxID, key string) string {
	raw := opType + "\n" + sandboxID + "\n" + key
	if opType == "create" {
		// Create keys are unique within (baseURL, callerScope) and start with an empty sandboxID
		// before POST; ignore sandboxID so post-create updates overwrite the pending_send record in place.
		raw = opType + "\n\n" + key
	}
	sum := sha256.Sum256([]byte(raw))
	return fmt.Sprintf("%s-%s.json", opType, hex.EncodeToString(sum[:12]))
}

// Put writes a recovery record atomically using temp file + Sync + Rename with 0600 permissions.
func (s *Store) Put(rec Record) error {
	if rec.OpType != "create" && rec.OpType != "upload" && rec.OpType != "exec" {
		return fmt.Errorf("invalid opType %q", rec.OpType)
	}
	if err := ValidateKey(rec.Key); err != nil {
		return err
	}
	now := time.Now().UTC().Format(time.RFC3339)
	rec.Version = CurrentVersion
	rec.BaseURL = strings.TrimRight(strings.TrimSpace(rec.BaseURL), "/")
	if strings.TrimSpace(rec.CallerScope) == "" && strings.TrimSpace(rec.CallerID) == "" && s.callerScope != "" {
		rec.CallerScope = s.callerScope
	}
	if rec.CreatedAt == "" {
		rec.CreatedAt = now
	}
	rec.UpdatedAt = now

	scopeDir := filepath.Join(s.rootDir, scopeID(rec.BaseURL, effectiveScope(rec)))
	if err := os.MkdirAll(scopeDir, 0o700); err != nil {
		return fmt.Errorf("create journal dir: %w", err)
	}

	raw, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal journal record: %w", err)
	}
	raw = append(raw, '\n')

	dst := filepath.Join(scopeDir, fileKey(rec.OpType, rec.SandboxID, rec.Key))
	tmp, err := os.CreateTemp(scopeDir, ".rec-*.tmp")
	if err != nil {
		return fmt.Errorf("create journal temp file: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		_ = tmp.Close()
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	_ = tmp.Chmod(0o600)
	if _, err := tmp.Write(raw); err != nil {
		return fmt.Errorf("write journal temp file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		return fmt.Errorf("sync journal temp file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close journal temp file: %w", err)
	}
	if err := os.Rename(tmpPath, dst); err != nil {
		return fmt.Errorf("commit journal record: %w", err)
	}
	cleanup = false

	// Opportunistically prune stale records older than retentionTTL in this scope.
	s.pruneScope(scopeDir, time.Now().UTC().Add(-retentionTTL))
	return nil
}

// List returns recovery records matching baseURL (and callerScope when non-empty), sorted newest first.
// When callerScope is empty, all local scope directories matching baseURL are scanned for offline inspection.
func (s *Store) List(baseURL, callerScope string) ([]Record, error) {
	normBase := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if normBase == "" {
		return nil, nil
	}
	scope := strings.TrimSpace(callerScope)
	var dirs []string
	if scope != "" {
		dirs = []string{filepath.Join(s.rootDir, scopeID(normBase, scope))}
	} else {
		rootEntries, err := os.ReadDir(s.rootDir)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil, nil
			}
			return nil, fmt.Errorf("read journal root dir: %w", err)
		}
		for _, e := range rootEntries {
			if e.IsDir() {
				dirs = append(dirs, filepath.Join(s.rootDir, e.Name()))
			}
		}
	}

	byKey := map[string]Record{}
	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return nil, fmt.Errorf("read journal dir: %w", err)
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
				continue
			}
			raw, err := os.ReadFile(filepath.Join(dir, e.Name()))
			if err != nil {
				continue
			}
			var rec Record
			if err := json.Unmarshal(raw, &rec); err != nil {
				continue
			}
			if rec.BaseURL != normBase {
				continue
			}
			if scope != "" && effectiveScope(rec) != scope {
				continue
			}
			dk := dedupKey(rec)
			if prev, exists := byKey[dk]; exists && !preferRecord(rec, prev) {
				continue
			}
			byKey[dk] = rec
		}
	}

	out := make([]Record, 0, len(byKey))
	for _, rec := range byKey {
		out = append(out, rec)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].UpdatedAt != out[j].UpdatedAt {
			return out[i].UpdatedAt > out[j].UpdatedAt
		}
		return out[i].Key > out[j].Key
	})
	return out, nil
}

func preferRecord(candidate, existing Record) bool {
	if candidate.UpdatedAt != existing.UpdatedAt {
		return candidate.UpdatedAt > existing.UpdatedAt
	}
	if (candidate.SandboxID != "") != (existing.SandboxID != "") {
		return candidate.SandboxID != ""
	}
	if existing.LastStatus == "pending_send" && candidate.LastStatus != "pending_send" {
		return true
	}
	return false
}

func (s *Store) pruneScope(scopeDir string, cutoff time.Time) {
	entries, err := os.ReadDir(scopeDir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		full := filepath.Join(scopeDir, e.Name())
		info, err := e.Info()
		if err != nil {
			continue
		}
		if info.ModTime().UTC().Before(cutoff) {
			_ = os.Remove(full)
		}
	}
}
