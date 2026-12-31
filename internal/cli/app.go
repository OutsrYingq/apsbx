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
		TokenEnv:      "AP_SANDBOX_TOKEN",
		HTTPTimeout:   apclient.DefaultHTTPTimeout,
		StreamTimeout: apclient.DefaultStreamTimeout,
	}
}

func (a *App) resolveActiveProfile(cf CommonFlags) (*profile.Profile, error) {
	requested := strings.TrimSpace(cf.Profile)
	if requested == "" {
		requested = strings.TrimSpace(a.Getenv("AP_SANDBOX_PROFILE"))
	}
	store, err := a.openProfileStore(cf)
	if err != nil {
		if requested != "" {
			return nil, err
		}
		return nil, nil
	}
	cfg, err := store.Load()
	if err != nil {
		if requested != "" || strings.TrimSpace(cf.ConfigFile) != "" || strings.TrimSpace(a.Getenv("AP_SANDBOX_CONFIG")) != "" {
			return nil, err
		}
		return nil, nil
	}
	name := requested
	if name == "" {
		name = cfg.DefaultProfile
	}
	if name == "" {
		return nil, nil
	}
	p, ok := cfg.Profiles[name]
	if !ok {
		if requested != "" {
			return nil, fmt.Errorf("profile %q not found in %s", requested, store.Path())
		}
		return nil, nil
	}
	return &p, nil
}

func (a *App) resolveClientAndJournal(cf CommonFlags) (*apclient.Client, *journal.Store, error) {
	prof, err := a.resolveActiveProfile(cf)
	if err != nil {
		return nil, nil, err
	}

	baseURL := strings.TrimSpace(cf.BaseURL)
	if baseURL == "" {
		baseURL = strings.TrimSpace(a.Getenv("AP_BASE_URL"))
	}
	if baseURL == "" && prof != nil {
		baseURL = strings.TrimSpace(prof.BaseURL)
	}
	if baseURL == "" {
		return nil, nil, errors.New("missing AP base URL: set AP_BASE_URL, pass --base-url, or configure a profile")
	}

	token, err := a.resolveToken(cf, prof)
	if err != nil {
		return nil, nil, err
	}

	caFile := strings.TrimSpace(cf.CAFile)
	if caFile == "" {
		caFile = strings.TrimSpace(a.Getenv("AP_CA_FILE"))
	}
	if caFile == "" && prof != nil {
		caFile = strings.TrimSpace(prof.CAFile)
	}

	client, err := apclient.New(apclient.Config{
		BaseURL:       baseURL,
		Token:         token,
		CAFile:        caFile,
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
	return client, store.WithCallerScope(journal.CallerScopeFromToken(token)), nil
}

func (a *App) resolveToken(cf CommonFlags, prof *profile.Profile) (string, error) {
	tokenFile := strings.TrimSpace(cf.TokenFile)
	if tokenFile == "" {
		tokenFile = strings.TrimSpace(a.Getenv("AP_SANDBOX_TOKEN_FILE"))
	}
	if tokenFile == "" && prof != nil && strings.TrimSpace(prof.TokenFile) != "" {
		tokenFile = strings.TrimSpace(prof.TokenFile)
	}
	if tokenFile != "" {
		raw, err := os.ReadFile(tokenFile)
		if err != nil {
			return "", fmt.Errorf("read token file: %w", err)
		}
		tok := strings.TrimSpace(string(raw))
		if tok == "" {
			return "", errors.New("token file is empty")
		}
		return tok, nil
	}

	envName := strings.TrimSpace(cf.TokenEnv)
	if (envName == "" || envName == "AP_SANDBOX_TOKEN") && prof != nil && strings.TrimSpace(prof.TokenEnv) != "" {
		envName = strings.TrimSpace(prof.TokenEnv)
	}
	if envName == "" {
		envName = "AP_SANDBOX_TOKEN"
	}
	tok := strings.TrimSpace(a.Getenv(envName))
	if tok == "" {
		return "", fmt.Errorf("missing sandbox token: set %s or AP_SANDBOX_TOKEN_FILE", envName)
	}
	return tok, nil
}

// Run executes the CLI command and returns a deterministic process exit code.
func (a *App) Run(ctx context.Context, args []string) int {
	rootCF := a.defaultCommonFlags()
	rootFS := flag.NewFlagSet("apsbx", flag.ContinueOnError)
	rootFS.SetOutput(io.Discard)
	rootCF.bind(rootFS)

	if err := rootFS.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			a.printRootHelp()
			return ExitOK
		}
		return a.emitUsageError("root", err.Error())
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
