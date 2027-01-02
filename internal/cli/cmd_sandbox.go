package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/OutsrYingq/apsbx/internal/apclient"
	"github.com/OutsrYingq/apsbx/internal/journal"
)

func (a *App) cmdCreate(ctx context.Context, cf CommonFlags, args []string) int {
	var (
		template                   string
		network                    string
		resourceProfile            string
		ttlSeconds                 int
		idleTimeoutSeconds         int
		queueTimeoutSeconds        int
		provisioningTimeoutSeconds int
		createKey                  string
		wait                       bool
		waitTimeout                time.Duration
		labelsFlag                 stringListFlag
	)
	fs := a.newSubFlagSet("create", &cf)
	fs.StringVar(&template, "template", "", "Required: pinned sandbox template name")
	fs.StringVar(&network, "network", "", "Optional network mode: none | internet | gateway-only | internet-gateway")
	fs.StringVar(&resourceProfile, "resource-profile", "", "Optional resource profile name")
	fs.IntVar(&ttlSeconds, "ttl", 0, "Optional sandbox TTL in seconds")
	fs.IntVar(&idleTimeoutSeconds, "idle-timeout", 0, "Optional idle timeout in seconds (30..1800)")
	fs.IntVar(&queueTimeoutSeconds, "queue-timeout", 0, "Optional queue timeout in seconds")
	fs.IntVar(&provisioningTimeoutSeconds, "provisioning-timeout", 0, "Optional provisioning timeout in seconds")
	fs.StringVar(&createKey, "key", "", "Optional explicit Idempotency-Key for create")
	fs.BoolVar(&wait, "wait", false, "Wait until sandbox reaches ready (or terminal) state")
	fs.DurationVar(&waitTimeout, "wait-timeout", 5*time.Minute, "Max local wait duration when --wait is set")
	fs.Var(&labelsFlag, "label", "Repeatable label k=v (max 8)")

	if ok, code := a.parseSubFlags("create", fs, args, false); !ok {
		return code
	}
	template = strings.TrimSpace(template)
	if template == "" {
		if conn, cErr := a.resolveConnection(cf, false); cErr == nil {
			template = strings.TrimSpace(conn.DefaultTemplate)
		}
	}
	if template == "" {
		return a.emitUsageError("create", "--template is required")
	}
	if network != "" && !isValidNetwork(network) {
		return a.emitUsageError("create", fmt.Sprintf("invalid --network %q: must be none, internet, gateway-only, or internet-gateway", network))
	}
	labels, err := parseLabelsMap(labelsFlag)
	if err != nil {
		return a.emitUsageError("create", err.Error())
	}

	client, store, err := a.resolveClientAndJournal(cf)
	if err != nil {
		return a.emitUsageError("create", err.Error())
	}

	if createKey == "" {
		createKey, err = journal.GenerateKey("cr")
		if err != nil {
			return a.emitError("create", err, errorHint{})
		}
	} else if err := journal.ValidateKey(createKey); err != nil {
		return a.emitUsageError("create", err.Error())
	}

	req := apclient.SandboxCreateRequest{
		Template:                   template,
		ResourceProfile:            strings.TrimSpace(resourceProfile),
		Network:                    network,
		QueueTimeoutSeconds:        queueTimeoutSeconds,
		ProvisioningTimeoutSeconds: provisioningTimeoutSeconds,
		IdleTimeoutSeconds:         idleTimeoutSeconds,
		TTLSeconds:                 ttlSeconds,
		Labels:                     labels,
	}

	rec := journal.Record{
		BaseURL:    client.BaseURL(),
		OpType:     "create",
		Key:        createKey,
		Target:     fmt.Sprintf("template=%s network=%s", template, defaultString(network, "server-default")),
		LastStatus: "pending_send",
	}
	if err := store.Put(rec); err != nil {
		return a.emitError("create", fmt.Errorf("persist create key before send: %w", err), errorHint{CreateKey: createKey})
	}

	var sbx apclient.SandboxView
	var status int
	for attempt := 0; attempt < 3; attempt++ {
		sbx, status, err = client.CreateSandbox(ctx, createKey, req)
		if err == nil {
			break
		}
		var apiErr *apclient.APIError
		if errors.As(err, &apiErr) && apiErr.IsQueueFull() && attempt < 2 && apiErr.RetryAfterSeconds > 0 && apiErr.RetryAfterSeconds <= 10 {
			a.progressf(cf.Quiet, "queue full, retrying same createKey in %ds...", apiErr.RetryAfterSeconds)
			if sleepErr := sleepContext(ctx, time.Duration(apiErr.RetryAfterSeconds)*time.Second); sleepErr != nil {
				err = sleepErr
				break
			}
			continue
		}
		break
	}

	if err != nil {
		// On ambiguous/transport failure, attempt one read-only GET by createKey (never replay POST with a new key).
		if shouldInspectByKeyOnError(err) {
			if lookup, getErr := client.GetSandboxByCreateKey(ctx, createKey); getErr == nil {
				sbx = lookup.Sandbox
				status = 200
				err = nil
			}
		}
	}
	if err != nil {
		rec.LastStatus = "failed"
		if shouldInspectByKeyOnError(err) {
			rec.LastStatus = "unknown"
		}
		var apiErr *apclient.APIError
		if errors.As(err, &apiErr) {
			rec.LastErrorCode = apiErr.Code
		}
		_ = store.Put(rec)
		return a.emitError("create", err, errorHint{CreateKey: createKey, MutatingWrite: true, ContextArgs: cf.contextArgs()})
	}

	rec.SandboxID = sbx.ID
	rec.LastStatus = sbx.State
	if sbx.DeadlineAt != nil {
		rec.DeadlineAt = *sbx.DeadlineAt
	}
	_ = store.Put(rec)

	waitTimedOut := false
	if wait && sbx.State != "ready" && !sbx.IsTerminal() {
		a.progressf(cf.Quiet, "waiting for sandbox %s to become ready...", sbx.ID)
		sbx, waitTimedOut, err = a.waitSandboxReady(ctx, client, sbx.ID, waitTimeout)
		if err != nil {
			return a.emitError("create", err, errorHint{SandboxID: sbx.ID, CreateKey: createKey, ContextArgs: cf.contextArgs()})
		}
		rec.LastStatus = sbx.State
		if sbx.DeadlineAt != nil {
			rec.DeadlineAt = *sbx.DeadlineAt
		}
		_ = store.Put(rec)
	}

	if wait && sbx.IsTerminal() {
		reason := ""
		if sbx.TerminationReason != nil {
			reason = *sbx.TerminationReason
		}
		out := ErrorOutput{
			OK:          false,
			Op:          "create",
			Category:    "gone",
			ErrorCode:   "SANDBOX_TERMINATED_BEFORE_READY",
			Message:     fmt.Sprintf("sandbox %s entered %s before becoming ready (reason=%s)", sbx.ID, sbx.State, reason),
			SandboxID:   sbx.ID,
			CreateKey:   createKey,
			NextAction:  "inspect_sandbox",
			NextCommand: prependContextArgs([]string{"apsbx", "inspect", "--sandbox", sbx.ID}, cf.contextArgs()),
		}
		_ = writeJSON(a.Stdout, out)
		return ExitGone
	}

	resp := map[string]any{
		"ok":           true,
		"op":           "create",
		"httpStatus":   status,
		"createKey":    createKey,
		"sandbox":      sbx,
		"waitTimedOut": waitTimedOut,
	}
	if waitTimedOut {
		resp["nextCommand"] = prependContextArgs([]string{"apsbx", "inspect", "--sandbox", sbx.ID}, cf.contextArgs())
	}
	return a.emitSuccess(resp)
}

func (a *App) waitSandboxReady(ctx context.Context, client *apclient.Client, sandboxID string, timeout time.Duration) (apclient.SandboxView, bool, error) {
	if timeout <= 0 {
		timeout = 5 * time.Minute
	}
	deadline := a.Now().Add(timeout)
	interval := 500 * time.Millisecond
	for {
		sbx, err := client.GetSandbox(ctx, sandboxID)
		if err != nil {
			return sbx, false, err
		}
		if sbx.State == "ready" || sbx.IsTerminal() {
			return sbx, false, nil
		}
		if !a.Now().Before(deadline) {
			return sbx, true, nil
		}
		if err := sleepContext(ctx, interval); err != nil {
			return sbx, false, err
		}
		if interval < 2*time.Second {
			interval += 250 * time.Millisecond
		}
	}
}

func (a *App) cmdList(ctx context.Context, cf CommonFlags, args []string) int {
	var (
		state      string
		limit      int
		cursor     string
		labelsFlag stringListFlag
	)
	fs := a.newSubFlagSet("list", &cf)
	fs.StringVar(&state, "state", "", "Optional state filter (queued|provisioning|ready|terminating|terminated|cancelled)")
	fs.IntVar(&limit, "limit", 20, "Page size (1..100)")
	fs.StringVar(&cursor, "cursor", "", "Optional pagination cursor")
	fs.Var(&labelsFlag, "label", "Repeatable exact label filter k=v or k:v (AND match, max 8)")

	if ok, code := a.parseSubFlags("list", fs, args, false); !ok {
		return code
	}
	queryLabels, err := normalizeLabelFilters(labelsFlag)
	if err != nil {
		return a.emitUsageError("list", err.Error())
	}
	client, _, err := a.resolveClientAndJournal(cf)
	if err != nil {
		return a.emitUsageError("list", err.Error())
	}

	res, err := client.ListSandboxes(ctx, apclient.ListSandboxesParams{
		State:  strings.TrimSpace(state),
		Labels: queryLabels,
		Limit:  limit,
		Cursor: strings.TrimSpace(cursor),
	})
	if err != nil {
		return a.emitError("list", err, errorHint{})
	}
	if res.Items == nil {
		res.Items = []apclient.SandboxView{}
	}
	return a.emitSuccess(map[string]any{
		"ok":         true,
		"op":         "list",
		"items":      res.Items,
		"count":      len(res.Items),
		"nextCursor": res.NextCursor,
	})
}

func (a *App) cmdInspect(ctx context.Context, cf CommonFlags, args []string) int {
	var sandboxID string
	fs := a.newSubFlagSet("inspect", &cf)
	fs.StringVar(&sandboxID, "sandbox", "", "Required: sandbox ID")
	if ok, code := a.parseSubFlags("inspect", fs, args, false); !ok {
		return code
	}
	sandboxID = strings.TrimSpace(sandboxID)
	if sandboxID == "" {
		return a.emitUsageError("inspect", "--sandbox is required")
	}
	client, _, err := a.resolveClientAndJournal(cf)
	if err != nil {
		return a.emitUsageError("inspect", err.Error())
	}
	sbx, err := client.GetSandbox(ctx, sandboxID)
	if err != nil {
		return a.emitError("inspect", err, errorHint{SandboxID: sandboxID})
	}
	return a.emitSuccess(map[string]any{
		"ok":      true,
		"op":      "inspect",
		"sandbox": sbx,
	})
}

func (a *App) cmdDelete(ctx context.Context, cf CommonFlags, args []string) int {
	var (
		sandboxID   string
		wait        bool
		waitTimeout time.Duration
	)
	fs := a.newSubFlagSet("delete", &cf)
	fs.StringVar(&sandboxID, "sandbox", "", "Required: sandbox ID")
	fs.BoolVar(&wait, "wait", false, "Wait until sandbox reaches terminated or cancelled state")
	fs.DurationVar(&waitTimeout, "wait-timeout", 2*time.Minute, "Max local wait duration when --wait is set")
	if ok, code := a.parseSubFlags("delete", fs, args, false); !ok {
		return code
	}
	sandboxID = strings.TrimSpace(sandboxID)
	if sandboxID == "" {
		return a.emitUsageError("delete", "--sandbox is required")
	}
	client, _, err := a.resolveClientAndJournal(cf)
	if err != nil {
		return a.emitUsageError("delete", err.Error())
	}

	sbx, status, err := client.DeleteSandbox(ctx, sandboxID)
	if err != nil {
		return a.emitError("delete", err, errorHint{SandboxID: sandboxID})
	}

	waitTimedOut := false
	if wait && !sbx.IsTerminal() {
		a.progressf(cf.Quiet, "waiting for sandbox %s cleanup confirmation...", sandboxID)
		deadline := a.Now().Add(waitTimeout)
		interval := 500 * time.Millisecond
		for !sbx.IsTerminal() {
			if !a.Now().Before(deadline) {
				waitTimedOut = true
				break
			}
			if err := sleepContext(ctx, interval); err != nil {
				return a.emitError("delete", err, errorHint{SandboxID: sandboxID})
			}
			sbx, err = client.GetSandbox(ctx, sandboxID)
			if err != nil {
				return a.emitError("delete", err, errorHint{SandboxID: sandboxID})
			}
			if interval < 2*time.Second {
				interval += 250 * time.Millisecond
			}
		}
	}

	return a.emitSuccess(map[string]any{
		"ok":           true,
		"op":           "delete",
		"httpStatus":   status,
		"sandbox":      sbx,
		"confirmed":    sbx.IsTerminal(),
		"waitTimedOut": waitTimedOut,
	})
}

func isValidNetwork(n string) bool {
	switch n {
	case "none", "internet", "gateway-only", "internet-gateway":
		return true
	default:
		return false
	}
}

func parseLabelsMap(items []string) (map[string]string, error) {
	if len(items) == 0 {
		return nil, nil
	}
	if len(items) > 8 {
		return nil, errors.New("at most 8 --label entries are allowed")
	}
	out := make(map[string]string, len(items))
	for _, raw := range items {
		k, v, ok := strings.Cut(raw, "=")
		if !ok {
			return nil, fmt.Errorf("invalid --label %q: expected key=value", raw)
		}
		if err := validateLabelKV(k, v); err != nil {
			return nil, err
		}
		if _, dup := out[k]; dup {
			return nil, fmt.Errorf("duplicate --label key %q", k)
		}
		out[k] = v
	}
	return out, nil
}

func normalizeLabelFilters(items []string) ([]string, error) {
	if len(items) == 0 {
		return nil, nil
	}
	if len(items) > 8 {
		return nil, errors.New("at most 8 --label filters are allowed")
	}
	seen := map[string]struct{}{}
	out := make([]string, 0, len(items))
	for _, raw := range items {
		var k, v string
		var ok bool
		if strings.Contains(raw, "=") {
			k, v, ok = strings.Cut(raw, "=")
		} else {
			k, v, ok = strings.Cut(raw, ":")
		}
		if !ok {
			return nil, fmt.Errorf("invalid --label filter %q: expected key=value or key:value", raw)
		}
		if err := validateLabelKV(k, v); err != nil {
			return nil, err
		}
		if _, dup := seen[k]; dup {
			return nil, fmt.Errorf("duplicate --label filter key %q", k)
		}
		seen[k] = struct{}{}
		out = append(out, k+":"+v)
	}
	return out, nil
}

func validateLabelKV(k, v string) error {
	if len(k) == 0 || len(k) > 32 {
		return fmt.Errorf("invalid label key %q: must be 1..32 chars matching [a-z0-9._-]", k)
	}
	for i := 0; i < len(k); i++ {
		c := k[i]
		ok := (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '.' || c == '_' || c == '-'
		if !ok {
			return fmt.Errorf("invalid label key %q: unsupported character %q", k, c)
		}
	}
	if !utf8.ValidString(v) || strings.ContainsRune(v, 0) || len(v) > 64 {
		return fmt.Errorf("invalid label value for %q: must be valid UTF-8 without NUL and <= 64 bytes", k)
	}
	return nil
}

func shouldInspectByKeyOnError(err error) bool {
	if errors.Is(err, apclient.ErrAmbiguousResponse) {
		return true
	}
	var apiErr *apclient.APIError
	if errors.As(err, &apiErr) {
		return apiErr.IsUnknown() || (apiErr.Status >= 502 && apiErr.Status <= 504)
	}
	return isTransportOrContextErr(err)
}

func defaultString(v, fallback string) string {
	if strings.TrimSpace(v) == "" {
		return fallback
	}
	return v
}
