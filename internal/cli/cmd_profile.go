package cli

import (
	"context"
	"fmt"
	"strings"

	"github.com/OutsrYingq/apsbx/internal/profile"
)

func (a *App) cmdProfile(_ context.Context, cf CommonFlags, args []string) int {
	if len(args) == 0 {
		return a.emitUsageError("profile", "subcommand required: 'apsbx profile list', 'apsbx profile set', or 'apsbx profile remove'")
	}
	sub := args[0]
	subArgs := args[1:]

	switch sub {
	case "list":
		return a.cmdProfileList(cf, subArgs)
	case "set":
		return a.cmdProfileSet(cf, subArgs)
	case "remove", "rm":
		return a.cmdProfileRemove(cf, subArgs)
	default:
		return a.emitUsageError("profile", fmt.Sprintf("unknown profile subcommand %q (expected list, set, or remove)", sub))
	}
}

func (a *App) openProfileStore(cf CommonFlags) (*profile.Store, error) {
	cfgPath := strings.TrimSpace(cf.ConfigFile)
	if cfgPath == "" {
		cfgPath = strings.TrimSpace(a.Getenv("AP_SANDBOX_CONFIG"))
	}
	return profile.Open(cfgPath)
}

func (a *App) cmdProfileList(cf CommonFlags, args []string) int {
	fs := a.newSubFlagSet("profile list", &cf)
	if ok, code := a.parseSubFlags("profile", fs, args, false); !ok {
		return code
	}
	store, err := a.openProfileStore(cf)
	if err != nil {
		return a.emitError("profile", err, errorHint{})
	}
	cfg, err := store.Load()
	if err != nil {
		return a.emitError("profile", err, errorHint{})
	}

	items := make([]map[string]any, 0, len(cfg.Profiles))
	for _, name := range cfg.SortedNames() {
		p := cfg.Profiles[name]
		items = append(items, map[string]any{
			"name":            name,
			"default":         name == cfg.DefaultProfile,
			"baseUrl":         p.BaseURL,
			"caFile":          p.CAFile,
			"tokenEnv":        p.TokenEnv,
			"tokenFile":       p.TokenFile,
			"defaultTemplate": p.DefaultTemplate,
		})
	}
	return a.emitSuccess(map[string]any{
		"ok":             true,
		"op":             "profile_list",
		"configPath":     store.Path(),
		"defaultProfile": cfg.DefaultProfile,
		"items":          items,
		"count":          len(items),
	})
}

func (a *App) cmdProfileSet(cf CommonFlags, args []string) int {
	var (
		name            string
		baseURL         string
		caFile          string
		tokenEnv        string
		tokenFile       string
		defaultTemplate string
		setDefault      bool
	)
	fs := a.newSubFlagSet("profile set", &cf)
	fs.StringVar(&name, "name", "", "Required: profile name (e.g. dev, staging, prod)")
	fs.StringVar(&baseURL, "profile-base-url", "", "AP Control Plane base URL (alias: --base-url)")
	fs.StringVar(&caFile, "profile-ca-file", "", "Optional PEM CA file path (alias: --ca-file)")
	fs.StringVar(&tokenEnv, "profile-token-env", "", "Optional token env var name (alias: --token-env)")
	fs.StringVar(&tokenFile, "profile-token-file", "", "Optional token file path (alias: --token-file)")
	fs.StringVar(&defaultTemplate, "default-template", "", "Optional default template name")
	fs.BoolVar(&setDefault, "default", false, "Set this profile as the default profile")

	if ok, code := a.parseSubFlags("profile", fs, args, false); !ok {
		return code
	}
	name = strings.TrimSpace(name)
	if err := profile.ValidateName(name); err != nil {
		return a.emitUsageError("profile", err.Error())
	}
	if baseURL == "" {
		baseURL = strings.TrimSpace(cf.BaseURL)
	}
	if caFile == "" {
		caFile = strings.TrimSpace(cf.CAFile)
	}
	if tokenEnv == "" && cf.TokenEnv != "" && cf.TokenEnv != "AP_SANDBOX_TOKEN" {
		tokenEnv = strings.TrimSpace(cf.TokenEnv)
	}
	if tokenFile == "" {
		tokenFile = strings.TrimSpace(cf.TokenFile)
	}

	p := profile.Profile{
		BaseURL:         strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		CAFile:          strings.TrimSpace(caFile),
		TokenEnv:        strings.TrimSpace(tokenEnv),
		TokenFile:       strings.TrimSpace(tokenFile),
		DefaultTemplate: strings.TrimSpace(defaultTemplate),
	}
	if err := profile.ValidateProfile(p); err != nil {
		return a.emitUsageError("profile", err.Error())
	}

	store, err := a.openProfileStore(cf)
	if err != nil {
		return a.emitError("profile", err, errorHint{})
	}
	cfg, err := store.Load()
	if err != nil {
		return a.emitError("profile", err, errorHint{})
	}
	cfg.Profiles[name] = p
	if setDefault {
		cfg.DefaultProfile = name
	}
	if err := store.Save(cfg); err != nil {
		return a.emitError("profile", err, errorHint{})
	}
	return a.emitSuccess(map[string]any{
		"ok":             true,
		"op":             "profile_set",
		"configPath":     store.Path(),
		"name":           name,
		"defaultProfile": cfg.DefaultProfile,
		"profile":        p,
	})
}

func (a *App) cmdProfileRemove(cf CommonFlags, args []string) int {
	var name string
	fs := a.newSubFlagSet("profile remove", &cf)
	fs.StringVar(&name, "name", "", "Required: profile name to remove")
	if ok, code := a.parseSubFlags("profile", fs, args, false); !ok {
		return code
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return a.emitUsageError("profile", "--name is required")
	}
	store, err := a.openProfileStore(cf)
	if err != nil {
		return a.emitError("profile", err, errorHint{})
	}
	cfg, err := store.Load()
	if err != nil {
		return a.emitError("profile", err, errorHint{})
	}
	if _, ok := cfg.Profiles[name]; !ok {
		return a.emitError("profile", fmt.Errorf("profile %q not found", name), errorHint{})
	}
	delete(cfg.Profiles, name)
	if cfg.DefaultProfile == name {
		cfg.DefaultProfile = ""
	}
	if err := store.Save(cfg); err != nil {
		return a.emitError("profile", err, errorHint{})
	}
	return a.emitSuccess(map[string]any{
		"ok":             true,
		"op":             "profile_remove",
		"configPath":     store.Path(),
		"removed":        name,
		"defaultProfile": cfg.DefaultProfile,
	})
}
