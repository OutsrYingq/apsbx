package profile

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const CurrentVersion = 1

// Profile stores strictly non-sensitive connection defaults for an AP instance.
// Raw bearer tokens MUST NEVER be persisted here; only tokenEnv or tokenFile references.
type Profile struct {
	BaseURL         string `json:"baseUrl"`
	CAFile          string `json:"caFile,omitempty"`
	TokenEnv        string `json:"tokenEnv,omitempty"`
	TokenFile       string `json:"tokenFile,omitempty"`
	DefaultTemplate string `json:"defaultTemplate,omitempty"`
}

type ConfigFile struct {
	Version        int                `json:"version"`
	DefaultProfile string             `json:"defaultProfile,omitempty"`
	Profiles       map[string]Profile `json:"profiles"`
}

type Store struct {
	path string
}

// Open opens the profile configuration store (without requiring the file to exist).
func Open(overridePath string) (*Store, error) {
	p := strings.TrimSpace(overridePath)
	if p == "" {
		p = strings.TrimSpace(os.Getenv("AP_SANDBOX_CONFIG"))
	}
	if p == "" {
		cfgBase, err := os.UserConfigDir()
		if err != nil || strings.TrimSpace(cfgBase) == "" {
			return nil, errors.New("cannot determine user config directory; set AP_SANDBOX_CONFIG")
		}
		p = filepath.Join(cfgBase, "apsbx", "profiles.json")
	}
	return &Store{path: p}, nil
}

func (s *Store) Path() string {
	return s.path
}

// Load reads profiles.json; returns an empty ConfigFile if the file does not exist yet.
func (s *Store) Load() (ConfigFile, error) {
	cfg := ConfigFile{
		Version:  CurrentVersion,
		Profiles: map[string]Profile{},
	}
	raw, err := os.ReadFile(s.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return cfg, nil
		}
		return cfg, fmt.Errorf("read profile config: %w", err)
	}
	// Reject unknown fields (e.g. an accidental "token" secret field) fail-closed.
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return cfg, fmt.Errorf("parse profile config %q (raw tokens are forbidden; only baseUrl/caFile/tokenEnv/tokenFile/defaultTemplate allowed): %w", s.path, err)
	}
	if cfg.Profiles == nil {
		cfg.Profiles = map[string]Profile{}
	}
	return cfg, nil
}

// Save writes profiles.json atomically with 0600 file permissions.
func (s *Store) Save(cfg ConfigFile) error {
	cfg.Version = CurrentVersion
	if cfg.Profiles == nil {
		cfg.Profiles = map[string]Profile{}
	}
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create profile config dir: %w", err)
	}
	raw, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal profile config: %w", err)
	}
	raw = append(raw, '\n')

	tmp, err := os.CreateTemp(dir, ".profiles-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp profile config: %w", err)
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
		return fmt.Errorf("write temp profile config: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		return fmt.Errorf("sync temp profile config: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp profile config: %w", err)
	}
	if err := os.Rename(tmpPath, s.path); err != nil {
		return fmt.Errorf("commit profile config: %w", err)
	}
	cleanup = false
	return nil
}

// ValidateName enforces clean profile names matching ^[a-z0-9][a-z0-9._-]{0,63}$.
func ValidateName(name string) error {
	if len(name) == 0 || len(name) > 64 {
		return fmt.Errorf("invalid profile name %q: must be 1..64 chars", name)
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		ok := (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || (i > 0 && (c == '.' || c == '_' || c == '-'))
		if !ok {
			return fmt.Errorf("invalid profile name %q: use lowercase letters, digits, '.', '_', or '-'", name)
		}
	}
	return nil
}

// ValidateProfile checks non-sensitive profile fields before saving.
func ValidateProfile(p Profile) error {
	rawBase := strings.TrimSpace(p.BaseURL)
	if rawBase == "" {
		return errors.New("profile baseUrl is required")
	}
	parsed, err := url.Parse(rawBase)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return fmt.Errorf("invalid profile baseUrl %q", rawBase)
	}
	if parsed.User != nil {
		return errors.New("profile baseUrl must not embed userinfo credentials")
	}
	if strings.ContainsAny(p.TokenEnv, " \t\r\n=") {
		return fmt.Errorf("invalid tokenEnv %q: must be an environment variable name, not a token value", p.TokenEnv)
	}
	return nil
}

// SortedNames returns sorted profile names.
func (c ConfigFile) SortedNames() []string {
	out := make([]string, 0, len(c.Profiles))
	for k := range c.Profiles {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
