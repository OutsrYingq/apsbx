package profile

import (
	"os"
	"path/filepath"
	"testing"
)

func TestStoreSaveLoadAndRejectsRawTokenField(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "profiles.json")
	store, err := Open(cfgPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	// Non-existent config loads cleanly as empty.
	cfg, err := store.Load()
	if err != nil || len(cfg.Profiles) != 0 {
		t.Fatalf("Load empty: cfg=%+v err=%v", cfg, err)
	}

	p := Profile{
		BaseURL:         "https://ap.example.internal",
		TokenEnv:        "AP_DEV_TOKEN",
		DefaultTemplate: "node24-dev",
	}
	if err := ValidateProfile(p); err != nil {
		t.Fatalf("ValidateProfile: %v", err)
	}
	cfg.DefaultProfile = "dev"
	cfg.Profiles["dev"] = p
	if err := store.Save(cfg); err != nil {
		t.Fatalf("Save: %v", err)
	}

	loaded, err := store.Load()
	if err != nil || loaded.DefaultProfile != "dev" || loaded.Profiles["dev"].BaseURL != p.BaseURL {
		t.Fatalf("Load saved: cfg=%+v err=%v", loaded, err)
	}

	// Manually inject a forbidden "token" field -> must fail closed.
	badJSON := `{"version":1,"profiles":{"dev":{"baseUrl":"https://ap.example.internal","token":"secret"}}}`
	if err := os.WriteFile(cfgPath, []byte(badJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Load(); err == nil {
		t.Fatal("expected Load to reject unknown 'token' field fail-closed")
	}
}

func TestValidateNameAndProfile(t *testing.T) {
	if err := ValidateName("prod-1.eu_west"); err != nil {
		t.Fatalf("expected valid name, got %v", err)
	}
	for _, bad := range []string{"", "UPPER", "-lead", "a/b", "has space"} {
		if err := ValidateName(bad); err == nil {
			t.Errorf("expected invalid profile name %q", bad)
		}
	}
	if err := ValidateProfile(Profile{BaseURL: "https://user:pass@ap.example.internal"}); err == nil {
		t.Error("expected userinfo in baseUrl to fail")
	}
	if err := ValidateProfile(Profile{BaseURL: "https://ap.example.internal", TokenEnv: "BAD=VALUE"}); err == nil {
		t.Error("expected '=' in tokenEnv to fail")
	}
}
