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

// Store persists per-operation recovery files atomically and isolated per (baseURL, callerID).
type Store struct {
	rootDir string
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

func scopeID(baseURL, callerID string) string {
	norm := strings.TrimRight(strings.TrimSpace(baseURL), "/") + "\n" + strings.TrimSpace(callerID)
	sum := sha256.Sum256([]byte(norm))
	return hex.EncodeToString(sum[:8])
}

func fileKey(opType, sandboxID, key string) string {
	sum := sha256.Sum256([]byte(opType + "\n" + sandboxID + "\n" + key))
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
	if rec.CreatedAt == "" {
		rec.CreatedAt = now
	}
	rec.UpdatedAt = now

	scopeDir := filepath.Join(s.rootDir, scopeID(rec.BaseURL, rec.CallerID))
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

// List returns recovery records matching baseURL (and callerID if non-empty), sorted newest first.
func (s *Store) List(baseURL, callerID string) ([]Record, error) {
	normBase := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	dirs := []string{}
	if normBase != "" {
		// Include both caller-scoped dir (when callerID known) and baseURL-only dir.
		dirs = append(dirs, filepath.Join(s.rootDir, scopeID(normBase, callerID)))
		if callerID != "" {
			dirs = append(dirs, filepath.Join(s.rootDir, scopeID(normBase, "")))
		}
	}

	seen := map[string]struct{}{}
	var out []Record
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
			if normBase != "" && rec.BaseURL != normBase {
				continue
			}
			if callerID != "" && rec.CallerID != "" && rec.CallerID != callerID {
				continue
			}
			dedup := rec.OpType + "\n" + rec.SandboxID + "\n" + rec.Key
			if _, ok := seen[dedup]; ok {
				continue
			}
			seen[dedup] = struct{}{}
			out = append(out, rec)
		}
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].UpdatedAt != out[j].UpdatedAt {
			return out[i].UpdatedAt > out[j].UpdatedAt
		}
		return out[i].Key > out[j].Key
	})
	return out, nil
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
