package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/OutsrYingq/apsbx/internal/apclient"
	"github.com/OutsrYingq/apsbx/internal/journal"
	"github.com/OutsrYingq/apsbx/internal/profile"
)

var (
	Version          = "0.1.0-dev"
	ContractBaseline = "baseline-v2.72"
)

// App encapsulates I/O and environment hooks so the CLI is fully testable in-process.
type App struct {
	Stdout io.Writer
	Stderr io.Writer
	Stdin  io.Reader
	Getenv func(string) string
	Now    func() time.Time
}

func NewApp() *App {
	return &App{
		Stdout: os.Stdout,
		Stderr: os.Stderr,
		Stdin:  os.Stdin,
		Getenv: os.Getenv,
		Now:    time.Now,
	}
}

// CommonFlags holds connection and output flags accepted both before and after a subcommand.
type CommonFlags struct {
	Profile       string
	ConfigFile    string
	BaseURL       string
	TokenEnv      string
	TokenFile     string
	CAFile        string
	StateDir      string
	Quiet         bool
	HTTPTimeout   time.Duration
	StreamTimeout time.Duration
}

func (c *CommonFlags) bind(fs *flag.FlagSet) {
	fs.StringVar(&c.Profile, "profile", c.Profile, "Optional named non-sensitive profile (default: $AP_SANDBOX_PROFILE or config default)")
	fs.StringVar(&c.ConfigFile, "config", c.ConfigFile, "Optional profile config file path (default: $AP_SANDBOX_CONFIG)")
	fs.StringVar(&c.BaseURL, "base-url", c.BaseURL, "AP Control Plane base URL (default: $AP_BASE_URL)")
	fs.StringVar(&c.TokenEnv, "token-env", c.TokenEnv, "Environment variable holding Caller Bearer token (default: AP_SANDBOX_TOKEN)")
	fs.StringVar(&c.TokenFile, "token-file", c.TokenFile, "Read Caller Bearer token from file (default: $AP_SANDBOX_TOKEN_FILE)")
	fs.StringVar(&c.CAFile, "ca-file", c.CAFile, "Optional PEM CA file for self-hosted HTTPS (default: $AP_CA_FILE)")
	fs.StringVar(&c.StateDir, "state-dir", c.StateDir, "Override local recovery journal directory (default: $AP_SANDBOX_STATE_DIR)")
	fs.BoolVar(&c.Quiet, "quiet", c.Quiet, "Suppress stderr progress messages")
	fs.DurationVar(&c.HTTPTimeout, "http-timeout", c.HTTPTimeout, "Per-request HTTP timeout (default: 45s)")
	fs.DurationVar(&c.StreamTimeout, "stream-timeout", c.StreamTimeout, "Streaming upload/download/export timeout (default: 330s)")
}

func (a *App) defaultCommonFlags() CommonFlags {
	return CommonFlags{
		HTTPTimeout:   apclient.DefaultHTTPTimeout,
		StreamTimeout: apclient.DefaultStreamTimeout,
	}
}

type resolvedConnection struct {
	BaseURL         string
	Token           string
	CAFile          string
	DefaultTemplate string
	ProfileName     string
}

func normalizeBaseURLForCompare(raw string) string {
	return strings.TrimRight(strings.TrimSpace(raw), "/")
}

func (a *App) resolveProfile(cf CommonFlags) (prof *profile.Profile, explicit bool, name string, err error) {
	requested := strings.TrimSpace(cf.Profile)
	if requested == "" {
		requested = strings.TrimSpace(a.Getenv("AP_SANDBOX_PROFILE"))
	}
	explicit = requested != ""

	store, err := a.openProfileStore(cf)
	if err != nil {
		if explicit {
			return nil, true, requested, err
		}
		return nil, false, "", nil
	}
	cfg, err := store.Load()
	if err != nil {
		if explicit || strings.TrimSpace(cf.ConfigFile) != "" || strings.TrimSpace(a.Getenv("AP_SANDBOX_CONFIG")) != "" {
			return nil, explicit, requested, err
		}
		return nil, false, "", nil
	}
	name = requested
	if name == "" {
		name = cfg.DefaultProfile
	}
	if name == "" {
		return nil, false, "", nil
	}
	p, ok := cfg.Profiles[name]
	if !ok {
		if explicit {
			return nil, true, requested, fmt.Errorf("profile %q not found in %s", requested, store.Path())
		}
		return nil, false, "", nil
	}
	return &p, explicit, name, nil
}

func (a *App) resolveConnection(cf CommonFlags, requireToken bool) (resolvedConnection, error) {
	var rc resolvedConnection

	prof, explicitProf, profName, err := a.resolveProfile(cf)
	if err != nil {
		return rc, err
	}

	explicitBaseURL := strings.TrimSpace(cf.BaseURL)
	envBaseURL := strings.TrimSpace(a.Getenv("AP_BASE_URL"))
	explicitTokenEnv := strings.TrimSpace(cf.TokenEnv)
	explicitTokenFile := strings.TrimSpace(cf.TokenFile)
	explicitCAFile := strings.TrimSpace(cf.CAFile)

	if explicitTokenEnv != "" && explicitTokenFile != "" {
		return rc, errors.New("cannot specify both --token-env and --token-file")
	}

	// Bind BaseURL and Profile as one cohesive connection identity so credentials never cross platforms.
	useProf := false
	switch {
	case explicitBaseURL != "":
		rc.BaseURL = explicitBaseURL
		if prof != nil {
			if normalizeBaseURLForCompare(explicitBaseURL) == normalizeBaseURLForCompare(prof.BaseURL) {
				useProf = true
			} else if explicitProf && explicitTokenEnv == "" && explicitTokenFile == "" {
				return rc, fmt.Errorf("--base-url %q differs from profile %q (%q); pass explicit --token-env/--token-file or omit --profile to avoid sending credentials to the wrong platform", explicitBaseURL, profName, prof.BaseURL)
			}
		}
	case explicitProf && prof != nil:
		// Explicit --profile / AP_SANDBOX_PROFILE takes precedence over stale AP_BASE_URL env vars.
		rc.BaseURL = strings.TrimSpace(prof.BaseURL)
		useProf = true
	case envBaseURL != "":
		rc.BaseURL = envBaseURL
		if prof != nil && normalizeBaseURLForCompare(envBaseURL) == normalizeBaseURLForCompare(prof.BaseURL) {
			useProf = true
		}
	case prof != nil:
		rc.BaseURL = strings.TrimSpace(prof.BaseURL)
		useProf = true
	}

	if rc.BaseURL == "" {
		return rc, errors.New("missing AP base URL: set AP_BASE_URL, pass --base-url, or configure a profile")
	}
	if useProf && prof != nil {
		rc.ProfileName = profName
		rc.DefaultTemplate = strings.TrimSpace(prof.DefaultTemplate)
	}

	// Resolve CA file bound to the chosen connection identity.
	switch {
	case explicitCAFile != "":
		rc.CAFile = explicitCAFile
	case useProf && explicitProf && strings.TrimSpace(prof.CAFile) != "":
		rc.CAFile = strings.TrimSpace(prof.CAFile)
	case strings.TrimSpace(a.Getenv("AP_CA_FILE")) != "":
		rc.CAFile = strings.TrimSpace(a.Getenv("AP_CA_FILE"))
	case useProf && prof != nil && strings.TrimSpace(prof.CAFile) != "":
		rc.CAFile = strings.TrimSpace(prof.CAFile)
	}

	if requireToken {
		tok, err := a.resolveBoundToken(explicitTokenEnv, explicitTokenFile, prof, useProf, explicitProf)
		if err != nil {
			return rc, err
		}
		rc.Token = tok
	}

	return rc, nil
}

func (a *App) resolveBoundToken(explicitTokenEnv, explicitTokenFile string, prof *profile.Profile, useProf, explicitProf bool) (string, error) {
	readFile := func(path string) (string, error) {
		raw, err := os.ReadFile(path)
		if err != nil {
			return "", fmt.Errorf("read token file: %w", err)
		}
		tok := strings.TrimSpace(string(raw))
		if tok == "" {
			return "", errors.New("token file is empty")
		}
		return tok, nil
	}

	// 1. Explicit CLI flags always win, and --token-env is never silently shadowed by a profile/env TokenFile.
	if explicitTokenFile != "" {
		return readFile(explicitTokenFile)
	}
	if explicitTokenEnv != "" {
		tok := strings.TrimSpace(a.Getenv(explicitTokenEnv))
		if tok == "" {
			return "", fmt.Errorf("missing sandbox token: environment variable %s is unset or empty", explicitTokenEnv)
		}
		return tok, nil
	}

	// 2. Explicit profile binds its own credential reference before ambient AP_SANDBOX_TOKEN* env vars.
	if useProf && explicitProf && prof != nil {
		if tf := strings.TrimSpace(prof.TokenFile); tf != "" {
			return readFile(tf)
		}
		if te := strings.TrimSpace(prof.TokenEnv); te != "" {
			tok := strings.TrimSpace(a.Getenv(te))
			if tok == "" {
				return "", fmt.Errorf("missing sandbox token for profile: environment variable %s is unset or empty", te)
			}
			return tok, nil
		}
	}

	// 3. Ambient AP_SANDBOX_TOKEN_FILE, then matching implicit profile, then default AP_SANDBOX_TOKEN.
	if envTF := strings.TrimSpace(a.Getenv("AP_SANDBOX_TOKEN_FILE")); envTF != "" {
		return readFile(envTF)
	}
	if useProf && prof != nil {
		if tf := strings.TrimSpace(prof.TokenFile); tf != "" {
			return readFile(tf)
		}
		if te := strings.TrimSpace(prof.TokenEnv); te != "" {
			tok := strings.TrimSpace(a.Getenv(te))
			if tok == "" {
				return "", fmt.Errorf("missing sandbox token: set %s or AP_SANDBOX_TOKEN_FILE", te)
			}
			return tok, nil
		}
	}
	tok := strings.TrimSpace(a.Getenv("AP_SANDBOX_TOKEN"))
	if tok == "" {
		return "", errors.New("missing sandbox token: set AP_SANDBOX_TOKEN or AP_SANDBOX_TOKEN_FILE")
	}
	return tok, nil
}

func (a *App) resolveClientAndJournal(cf CommonFlags) (*apclient.Client, *journal.Store, error) {
	conn, err := a.resolveConnection(cf, true)
	if err != nil {
		return nil, nil, err
	}

	client, err := apclient.New(apclient.Config{
		BaseURL:       conn.BaseURL,
		Token:         conn.Token,
		CAFile:        conn.CAFile,
		HTTPTimeout:   cf.HTTPTimeout,
		StreamTimeout: cf.StreamTimeout,
		UserAgent:     "apsbx/" + Version,
	})
	if err != nil {
		return nil, nil, err
	}

	stateDir := strings.TrimSpace(cf.StateDir)
	if stateDir == "" {
		stateDir = strings.TrimSpace(a.Getenv("AP_SANDBOX_STATE_DIR"))
	}
	store, err := journal.Open(stateDir)
	if err != nil {
		return nil, nil, err
	}
	return client, store.WithCallerScope(journal.CallerScopeFromToken(conn.Token)), nil
}

func (c CommonFlags) contextArgs() []string {
	var out []string
	if v := strings.TrimSpace(c.Profile); v != "" {
		out = append(out, "--profile", v)
	}
	if v := strings.TrimSpace(c.ConfigFile); v != "" {
		out = append(out, "--config", v)
	}
	if v := strings.TrimSpace(c.BaseURL); v != "" {
		out = append(out, "--base-url", v)
	}
	if v := strings.TrimSpace(c.TokenEnv); v != "" {
		out = append(out, "--token-env", v)
	}
	if v := strings.TrimSpace(c.TokenFile); v != "" {
		out = append(out, "--token-file", v)
	}
	if v := strings.TrimSpace(c.CAFile); v != "" {
		out = append(out, "--ca-file", v)
	}
	if v := strings.TrimSpace(c.StateDir); v != "" {
		out = append(out, "--state-dir", v)
	}
	return out
}

// Run executes the CLI command and returns a deterministic process exit code.
func (a *App) Run(ctx context.Context, args []string) int {
	rootCF := a.defaultCommonFlags()
	var showVersion bool
	rootFS := flag.NewFlagSet("apsbx", flag.ContinueOnError)
	rootFS.SetOutput(io.Discard)
	rootCF.bind(rootFS)
	rootFS.BoolVar(&showVersion, "version", false, "Print CLI version and contract baseline")
	rootFS.BoolVar(&showVersion, "v", false, "Print CLI version and contract baseline (shorthand)")

	if err := rootFS.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			a.printRootHelp()
			return ExitOK
		}
		return a.emitUsageError("root", err.Error())
	}
	if showVersion {
		return a.emitSuccess(map[string]any{
			"ok":               true,
			"op":               "version",
			"version":          Version,
			"contractBaseline": ContractBaseline,
		})
	}

	rest := rootFS.Args()
	if len(rest) == 0 {
		a.printRootHelp()
		return ExitOK
	}

	cmd := rest[0]
	subArgs := rest[1:]

	switch cmd {
	case "help", "-h", "--help":
		a.printRootHelp()
		return ExitOK
	case "version", "--version":
		return a.emitSuccess(map[string]any{
			"ok":               true,
			"op":               "version",
			"version":          Version,
			"contractBaseline": ContractBaseline,
		})
	case "doctor":
		return a.cmdDoctor(ctx, rootCF, subArgs)
	case "templates":
		return a.cmdTemplates(ctx, rootCF, subArgs)
	case "create":
		return a.cmdCreate(ctx, rootCF, subArgs)
	case "list":
		return a.cmdList(ctx, rootCF, subArgs)
	case "inspect":
		return a.cmdInspect(ctx, rootCF, subArgs)
	case "delete":
		return a.cmdDelete(ctx, rootCF, subArgs)
	case "upload":
		return a.cmdUpload(ctx, rootCF, subArgs)
	case "download":
		return a.cmdDownload(ctx, rootCF, subArgs)
	case "export":
		return a.cmdExport(ctx, rootCF, subArgs)
	case "exec":
		return a.cmdExec(ctx, rootCF, subArgs)
	case "wait":
		return a.cmdWait(ctx, rootCF, subArgs)
	case "logs":
		return a.cmdLogs(ctx, rootCF, subArgs)
	case "history":
		return a.cmdHistory(ctx, rootCF, subArgs)
	case "kill":
		return a.cmdKill(ctx, rootCF, subArgs)
	case "recover":
		return a.cmdRecover(ctx, rootCF, subArgs)
	case "profile":
		return a.cmdProfile(ctx, rootCF, subArgs)
	case "skill":
		return a.cmdSkill(ctx, subArgs)
	default:
		return a.emitUsageError(cmd, fmt.Sprintf("unknown command %q (run 'apsbx --help')", cmd))
	}
}

func (a *App) newSubFlagSet(name string, cf *CommonFlags) *flag.FlagSet {
	fs := flag.NewFlagSet("apsbx "+name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	if cf != nil {
		cf.bind(fs)
	}
	return fs
}

func (a *App) parseSubFlags(op string, fs *flag.FlagSet, args []string, allowPositional bool) (bool, int) {
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fs.SetOutput(a.Stderr)
			fs.Usage()
			return false, ExitOK
		}
		return false, a.emitUsageError(op, err.Error())
	}
	if !allowPositional && fs.NArg() > 0 {
		return false, a.emitUsageError(op, fmt.Sprintf("unexpected positional arguments: %v", fs.Args()))
	}
	return true, ExitOK
}

func (a *App) printRootHelp() {
	_, _ = fmt.Fprintln(a.Stderr, `apsbx — AI-native CLI for AgentPlatform Sandbox (baseline-v2.72)

Usage:
  apsbx <command> [flags]

Commands:
  doctor       Check connectivity, caller identity, allowedNetworks, quotas, and limits
  templates    List pinned sandbox templates or inspect one (--name)
  create       Create a sandbox (optional --wait until ready)
  list         List sandboxes for this caller (--state, --label k=v, --limit, --cursor)
  inspect      Read current state of a sandbox (--sandbox)
  upload       Atomically upload a directory (--src) or single file (--file)
  exec         Run a command inside a sandbox (-- <argv...>, optional --wait)
  wait         Wait on an existing execId with bounded long-polling
  logs         Fetch SHA-256 verified stdout/stderr log slices or save to --out
  history      List recorded execs for a sandbox
  kill         Stop an in-flight exec without deleting the sandbox
  download     Download & verify a single regular file from /work
  export       Stream & verify multipart/mixed tar.gz + manifest export
  delete       Release a sandbox (optional --wait until terminal)
  recover      Inspect lost-receipt operations by key or list local recovery journal
  profile      Manage non-sensitive AP connection profiles (list | set | remove)
  skill        List, install, or inspect the embedded unified Agent Skill (list | install | status)
  version      Print CLI version and contract baseline

Auth & Transport Environment:
  AP_BASE_URL             Control Plane base URL (required unless --base-url)
  AP_SANDBOX_TOKEN        Caller Bearer token (never passed as a CLI flag)
  AP_SANDBOX_TOKEN_FILE   Optional path to file containing Caller Bearer token
  AP_CA_FILE              Optional PEM CA bundle for self-hosted HTTPS
  AP_SANDBOX_STATE_DIR    Optional override for local recovery journal directory

All commands emit one JSON object to stdout and progress messages to stderr.`)
}

// stringListFlag implements flag.Value for repeatable string flags.
type stringListFlag []string

func (s *stringListFlag) String() string {
	return strings.Join(*s, ",")
}

func (s *stringListFlag) Set(v string) error {
	*s = append(*s, v)
	return nil
}

func sleepContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
