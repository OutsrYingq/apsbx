package cli

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/OutsrYingq/apsbx/internal/apclient"
	"github.com/OutsrYingq/apsbx/internal/journal"
)

const (
	maxExecStdinBytes    = 1024 * 1024
	defaultPreviewBytes  = 8192
	defaultLogsMaxBytes  = 65536
	maxWaitPollMs        = 30000
)

func (a *App) cmdExec(ctx context.Context, cf CommonFlags, args []string) int {
	var (
		sandboxID      string
		cwd            string
		stdinFile      string
		readStdin      bool
		timeoutSeconds int
		injectGateway  bool
		opKey          string
		wait           bool
		waitTimeout    time.Duration
		previewBytes   int64
		envFlag        stringListFlag
	)
	fs := a.newSubFlagSet("exec", &cf)
	fs.StringVar(&sandboxID, "sandbox", "", "Required: sandbox ID")
	fs.StringVar(&cwd, "cwd", "", "Optional working directory inside /work (defaults to template defaultWorkdir)")
	fs.Var(&envFlag, "env", "Repeatable non-reserved env K=V (cannot override HOME, TMPDIR, AP_*)")
	fs.StringVar(&stdinFile, "stdin-file", "", "Optional local file (<= 1 MiB) passed as stdinBase64")
	fs.BoolVar(&readStdin, "stdin", false, "Read stdin stream (<= 1 MiB) as stdinBase64")
	fs.IntVar(&timeoutSeconds, "timeout", 0, "Optional remote exec timeout in seconds")
	fs.BoolVar(&injectGateway, "inject-gateway", false, "Explicitly request AP model gateway credentials for this exec")
	fs.StringVar(&opKey, "key", "", "Optional explicit Idempotency-Key (opKey)")
	fs.BoolVar(&wait, "wait", false, "Wait for exec completion via bounded long-polling and attach bounded log preview")
	fs.DurationVar(&waitTimeout, "wait-timeout", 0, "Optional local wait budget when --wait is set")
	fs.Int64Var(&previewBytes, "preview-bytes", defaultPreviewBytes, "Max bytes per stream for log preview when --wait finishes (0 disables)")

	if ok, code := a.parseSubFlags("exec", fs, args, true); !ok {
		return code
	}
	sandboxID = strings.TrimSpace(sandboxID)
	if sandboxID == "" {
		return a.emitUsageError("exec", "--sandbox is required")
	}
	argv := fs.Args()
	if len(argv) == 0 {
		return a.emitUsageError("exec", "command argv is required after -- (e.g. apsbx exec --sandbox <id> -- go test ./...)")
	}
	if stdinFile != "" && readStdin {
		return a.emitUsageError("exec", "cannot specify both --stdin-file and --stdin")
	}
	envMap, err := parseExecEnv(envFlag)
	if err != nil {
		return a.emitUsageError("exec", err.Error())
	}

	var stdinB64 string
	if stdinFile != "" {
		raw, err := readLimitedFile(stdinFile, maxExecStdinBytes)
		if err != nil {
			return a.emitUsageError("exec", fmt.Sprintf("read --stdin-file: %v", err))
		}
		if len(raw) > 0 {
			stdinB64 = base64.StdEncoding.EncodeToString(raw)
		}
	} else if readStdin {
		raw, err := readLimitedReader(a.Stdin, maxExecStdinBytes)
		if err != nil {
			return a.emitUsageError("exec", fmt.Sprintf("read --stdin: %v", err))
		}
		if len(raw) > 0 {
			stdinB64 = base64.StdEncoding.EncodeToString(raw)
		}
	}

	client, store, err := a.resolveClientAndJournal(cf)
	if err != nil {
		return a.emitUsageError("exec", err.Error())
	}
	if opKey == "" {
		opKey, err = journal.GenerateKey("ex")
		if err != nil {
			return a.emitError("exec", err, errorHint{SandboxID: sandboxID})
		}
	} else if err := journal.ValidateKey(opKey); err != nil {
		return a.emitUsageError("exec", err.Error())
	}

	req := apclient.SandboxExecRequest{
		Argv:           argv,
		Cwd:            strings.TrimSpace(cwd),
		Env:            envMap,
		StdinBase64:    stdinB64,
		TimeoutSeconds: timeoutSeconds,
		InjectGateway:  injectGateway,
	}

	// Persist ONLY non-sensitive recovery metadata BEFORE POST (never argv/env/stdin).
	rec := journal.Record{
		BaseURL:    client.BaseURL(),
		OpType:     "exec",
		Key:        opKey,
		SandboxID:  sandboxID,
		Target:     fmt.Sprintf("cwd=%s injectGateway=%t", defaultString(cwd, "default"), injectGateway),
		LastStatus: "pending_send",
	}
	if err := store.Put(rec); err != nil {
		return a.emitError("exec", fmt.Errorf("persist exec key before send: %w", err), errorHint{SandboxID: sandboxID, OpKey: opKey})
	}

	var execView apclient.SandboxExecView
	var status int
	for attempt := 0; attempt < 3; attempt++ {
		execView, status, err = client.CreateExec(ctx, sandboxID, opKey, req)
		if err == nil {
			break
		}
		var apiErr *apclient.APIError
		if errors.As(err, &apiErr) && apiErr.IsBusy() && attempt < 2 && apiErr.RetryAfterSeconds > 0 && apiErr.RetryAfterSeconds <= 10 {
			a.progressf(cf.Quiet, "sandbox busy, retrying same opKey in %ds...", apiErr.RetryAfterSeconds)
			if sleepErr := sleepContext(ctx, time.Duration(apiErr.RetryAfterSeconds)*time.Second); sleepErr != nil {
				err = sleepErr
				break
			}
			continue
		}
		break
	}

	if err != nil && shouldInspectByKeyOnError(err) {
		if got, getErr := client.GetExecByKey(ctx, sandboxID, opKey); getErr == nil && got.Status != "unknown" {
			execView = got
			status = 200
			err = nil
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
		return a.emitError("exec", err, errorHint{
			SandboxID:     sandboxID,
			OpKey:         opKey,
			MutatingWrite: true,
			ContextArgs:   cf.contextArgs(),
		})
	}

	rec.ExecID = execView.ExecID
	rec.LastStatus = execView.Status
	_ = store.Put(rec)

	localWaitTimedOut := false
	if wait && !execView.IsTerminal() && execView.Status != "unknown" {
		if waitTimeout <= 0 {
			if execView.TimeoutSeconds > 0 {
				waitTimeout = time.Duration(execView.TimeoutSeconds+60) * time.Second
			} else {
				waitTimeout = 6 * time.Minute
			}
		}
		a.progressf(cf.Quiet, "waiting for exec %s in sandbox %s...", execView.ExecID, sandboxID)
		execView, localWaitTimedOut, err = a.pollExecUntilDone(ctx, client, sandboxID, execView.ExecID, waitTimeout)
		if err != nil {
			return a.emitError("exec", err, errorHint{SandboxID: sandboxID, OpKey: opKey, ExecID: execView.ExecID, ContextArgs: cf.contextArgs()})
		}
		rec.LastStatus = execView.Status
		_ = store.Put(rec)
	}

	if execView.Status == "unknown" {
		out := ErrorOutput{
			OK:          false,
			Op:          "exec",
			Category:    "unknown",
			ErrorCode:   "SANDBOX_EXEC_STATUS_UNKNOWN",
			Message:     "exec status is unknown on control plane; inspect by key before taking further action",
			RetrySafe:   false,
			SandboxID:   sandboxID,
			OpKey:       opKey,
			ExecID:      execView.ExecID,
			WriteFenced: true,
			NextAction:  "inspect_by_key",
			NextCommand: prependContextArgs([]string{"apsbx", "recover", "--sandbox", sandboxID, "--exec-key", opKey}, cf.contextArgs()),
		}
		_ = writeJSON(a.Stdout, out)
		return ExitUnknown
	}

	resp := map[string]any{
		"ok":           true,
		"op":           "exec",
		"httpStatus":   status,
		"opKey":        opKey,
		"exec":         execView,
		"waitTimedOut": localWaitTimedOut,
	}
	if localWaitTimedOut {
		resp["nextCommand"] = prependContextArgs([]string{"apsbx", "wait", "--sandbox", sandboxID, "--exec", execView.ExecID}, cf.contextArgs())
	}
	if wait && execView.IsTerminal() && execView.ContentAvailable && previewBytes > 0 {
		resp["logPreview"] = a.fetchLogPreview(ctx, client, sandboxID, execView, previewBytes)
	}
	return a.emitSuccess(resp)
}

func (a *App) cmdWait(ctx context.Context, cf CommonFlags, args []string) int {
	var (
		sandboxID    string
		execID       string
		waitTimeout  time.Duration
		onceWaitMs   int
		previewBytes int64
	)
	fs := a.newSubFlagSet("wait", &cf)
	fs.StringVar(&sandboxID, "sandbox", "", "Required: sandbox ID")
	fs.StringVar(&execID, "exec", "", "Required: exec ID")
	fs.DurationVar(&waitTimeout, "wait-timeout", 5*time.Minute, "Overall bounded wait duration")
	fs.IntVar(&onceWaitMs, "wait-ms", 0, "Optional single long-poll duration in ms (1..30000); overrides loop")
	fs.Int64Var(&previewBytes, "preview-bytes", defaultPreviewBytes, "Max preview bytes per stream once finished (0 disables)")

	if ok, code := a.parseSubFlags("wait", fs, args, false); !ok {
		return code
	}
	sandboxID = strings.TrimSpace(sandboxID)
	execID = strings.TrimSpace(execID)
	if sandboxID == "" || execID == "" {
		return a.emitUsageError("wait", "--sandbox and --exec are required")
	}
	if onceWaitMs < 0 || onceWaitMs > maxWaitPollMs {
		return a.emitUsageError("wait", "--wait-ms must be between 0 and 30000")
	}

	client, _, err := a.resolveClientAndJournal(cf)
	if err != nil {
		return a.emitUsageError("wait", err.Error())
	}

	var execView apclient.SandboxExecView
	var localWaitTimedOut bool
	if onceWaitMs > 0 {
		execView, err = client.GetExec(ctx, sandboxID, execID, onceWaitMs)
		if err != nil {
			return a.emitError("wait", err, errorHint{SandboxID: sandboxID, ExecID: execID})
		}
		localWaitTimedOut = execView.WaitTimedOut && !execView.IsTerminal()
	} else {
		execView, localWaitTimedOut, err = a.pollExecUntilDone(ctx, client, sandboxID, execID, waitTimeout)
		if err != nil {
			return a.emitError("wait", err, errorHint{SandboxID: sandboxID, ExecID: execID})
		}
	}

	resp := map[string]any{
		"ok":           true,
		"op":           "wait",
		"exec":         execView,
		"waitTimedOut": localWaitTimedOut,
	}
	if localWaitTimedOut {
		resp["nextCommand"] = prependContextArgs([]string{"apsbx", "wait", "--sandbox", sandboxID, "--exec", execID}, cf.contextArgs())
	}
	if execView.IsTerminal() && execView.ContentAvailable && previewBytes > 0 {
		resp["logPreview"] = a.fetchLogPreview(ctx, client, sandboxID, execView, previewBytes)
	}
	return a.emitSuccess(resp)
}

func (a *App) pollExecUntilDone(ctx context.Context, client *apclient.Client, sandboxID, execID string, timeout time.Duration) (apclient.SandboxExecView, bool, error) {
	if timeout <= 0 {
		timeout = 5 * time.Minute
	}
	deadline := a.Now().Add(timeout)
	for {
		rem := time.Until(deadline)
		if !a.Now().Before(deadline) {
			view, err := client.GetExec(ctx, sandboxID, execID, 0)
			if err != nil {
				return view, false, err
			}
			return view, !view.IsTerminal(), nil
		}
		pollMs := maxWaitPollMs
		if remMs := int(rem.Milliseconds()); remMs < pollMs {
			if remMs < 1000 {
				pollMs = 1000
			} else {
				pollMs = remMs
			}
		}
		view, err := client.GetExec(ctx, sandboxID, execID, pollMs)
		if err != nil {
			return view, false, err
		}
		if view.IsTerminal() || view.Status == "unknown" {
			return view, false, nil
		}
		if !a.Now().Before(deadline) {
			return view, true, nil
		}
	}
}

func (a *App) fetchLogPreview(ctx context.Context, client *apclient.Client, sandboxID string, execView apclient.SandboxExecView, maxBytes int64) map[string]any {
	preview := map[string]any{
		"maxBytesPerStream": maxBytes,
	}
	if execView.StdoutRetainedBytes > 0 {
		if sl, err := client.GetExecLogs(ctx, sandboxID, execView.ExecID, "stdout", 0, maxBytes); err == nil {
			preview["stdout"] = formatLogDataForJSON(sl)
		}
	}
	if execView.StderrRetainedBytes > 0 {
		if sl, err := client.GetExecLogs(ctx, sandboxID, execView.ExecID, "stderr", 0, maxBytes); err == nil {
			preview["stderr"] = formatLogDataForJSON(sl)
		}
	}
	return preview
}

func formatLogDataForJSON(sl apclient.LogSlice) map[string]any {
	m := map[string]any{
		"offset":        sl.Offset,
		"nextOffset":    sl.NextOffset,
		"totalBytes":    sl.TotalBytes,
		"emittedBytes":  sl.EmittedBytes,
		"truncated":     sl.Truncated,
		"eof":           sl.EOF,
		"moreAvailable": !sl.EOF,
		"sliceSha256":   sl.SliceSHA256,
		"source":        sl.Source,
	}
	if utf8.Valid(sl.Data) {
		m["encoding"] = "utf-8"
		m["text"] = string(sl.Data)
	} else {
		m["encoding"] = "base64"
		m["dataBase64"] = base64.StdEncoding.EncodeToString(sl.Data)
	}
	return m
}

func (a *App) cmdLogs(ctx context.Context, cf CommonFlags, args []string) int {
	var (
		sandboxID string
		execID    string
		stream    string
		offset    int64
		maxBytes  int64
		outFile   string
		overwrite bool
	)
	fs := a.newSubFlagSet("logs", &cf)
	fs.StringVar(&sandboxID, "sandbox", "", "Required: sandbox ID")
	fs.StringVar(&execID, "exec", "", "Required: exec ID")
	fs.StringVar(&stream, "stream", "stdout", "Log stream: stdout | stderr")
	fs.Int64Var(&offset, "offset", 0, "Start byte offset")
	fs.Int64Var(&maxBytes, "max-bytes", defaultLogsMaxBytes, "Max bytes per slice (1..4194304)")
	fs.StringVar(&outFile, "out", "", "Optional local file to save all verified slices from --offset to EOF")
	fs.BoolVar(&overwrite, "overwrite", false, "Allow overwriting --out file if it already exists")

	if ok, code := a.parseSubFlags("logs", fs, args, false); !ok {
		return code
	}
	sandboxID = strings.TrimSpace(sandboxID)
	execID = strings.TrimSpace(execID)
	if sandboxID == "" || execID == "" {
		return a.emitUsageError("logs", "--sandbox and --exec are required")
	}
	if stream != "stdout" && stream != "stderr" {
		return a.emitUsageError("logs", "--stream must be stdout or stderr")
	}
	if offset < 0 || maxBytes <= 0 || maxBytes > apclient.MaxLogSliceBytes {
		return a.emitUsageError("logs", "--offset must be >= 0 and --max-bytes must be in 1..4194304")
	}

	client, _, err := a.resolveClientAndJournal(cf)
	if err != nil {
		return a.emitUsageError("logs", err.Error())
	}

	if outFile != "" {
		return a.downloadLogsToFile(ctx, cf, client, sandboxID, execID, stream, offset, maxBytes, outFile, overwrite)
	}

	sl, err := client.GetExecLogs(ctx, sandboxID, execID, stream, offset, maxBytes)
	if err != nil {
		return a.emitError("logs", err, errorHint{SandboxID: sandboxID, ExecID: execID, ContextArgs: cf.contextArgs()})
	}
	res := formatLogDataForJSON(sl)
	res["ok"] = true
	res["op"] = "logs"
	res["sandboxId"] = sandboxID
	res["execId"] = execID
	res["stream"] = sl.Stream
	return a.emitSuccess(res)
}

func (a *App) downloadLogsToFile(ctx context.Context, cf CommonFlags, client *apclient.Client, sandboxID, execID, stream string, startOffset, sliceSize int64, outPath string, overwrite bool) int {
	ctxArgs := cf.contextArgs()
	if !overwrite {
		if _, err := os.Lstat(outPath); err == nil {
			return a.emitError("logs", fmt.Errorf("%w: %s", apclient.ErrLocalExists, outPath), errorHint{SandboxID: sandboxID, ExecID: execID, SandboxPreserved: true, ContextArgs: ctxArgs})
		}
	}
	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		return a.emitError("logs", err, errorHint{SandboxID: sandboxID, ExecID: execID, SandboxPreserved: true, ContextArgs: ctxArgs})
	}
	tmp, err := os.CreateTemp(filepath.Dir(outPath), ".apsbx-log-*")
	if err != nil {
		return a.emitError("logs", err, errorHint{SandboxID: sandboxID, ExecID: execID, SandboxPreserved: true, ContextArgs: ctxArgs})
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		_ = tmp.Close()
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	curOffset := startOffset
	var written int64
	slices := 0
	var last apclient.LogSlice
	for {
		sl, err := client.GetExecLogs(ctx, sandboxID, execID, stream, curOffset, sliceSize)
		if err != nil {
			return a.emitError("logs", err, errorHint{SandboxID: sandboxID, ExecID: execID, SandboxPreserved: true, ContextArgs: ctxArgs})
		}
		if len(sl.Data) > 0 {
			n, wErr := tmp.Write(sl.Data)
			if wErr != nil {
				return a.emitError("logs", wErr, errorHint{SandboxID: sandboxID, ExecID: execID, SandboxPreserved: true, ContextArgs: ctxArgs})
			}
			written += int64(n)
		}
		slices++
		last = sl
		if sl.EOF {
			curOffset = sl.NextOffset
			break
		}
		if sl.NextOffset < curOffset {
			return a.emitError("logs", fmt.Errorf("%w: log pagination moved backwards (%d < %d)", apclient.ErrIntegrity, sl.NextOffset, curOffset), errorHint{SandboxID: sandboxID, ExecID: execID, SandboxPreserved: true, ContextArgs: ctxArgs})
		}
		if sl.NextOffset == curOffset {
			// Exec is still running and has emitted no additional bytes beyond curOffset yet.
			// Save the verified snapshot cleanly instead of falsely reporting integrity corruption.
			break
		}
		curOffset = sl.NextOffset
	}
	if err := tmp.Sync(); err != nil {
		return a.emitError("logs", err, errorHint{SandboxID: sandboxID, ExecID: execID, SandboxPreserved: true, ContextArgs: ctxArgs})
	}
	if err := tmp.Close(); err != nil {
		return a.emitError("logs", err, errorHint{SandboxID: sandboxID, ExecID: execID, SandboxPreserved: true, ContextArgs: ctxArgs})
	}
	if err := apclient.CommitTempFile(tmpPath, outPath, overwrite, 0o644); err != nil {
		return a.emitError("logs", err, errorHint{SandboxID: sandboxID, ExecID: execID, SandboxPreserved: true, ContextArgs: ctxArgs})
	}
	cleanup = false

	res := map[string]any{
		"ok":            true,
		"op":            "logs",
		"sandboxId":     sandboxID,
		"execId":        execID,
		"stream":        stream,
		"out":           outPath,
		"bytesWritten":  written,
		"nextOffset":    curOffset,
		"slices":        slices,
		"totalBytes":    last.TotalBytes,
		"emittedBytes":  last.EmittedBytes,
		"truncated":     last.Truncated,
		"eof":           last.EOF,
		"moreAvailable": !last.EOF,
		"partial":       !last.EOF,
		"source":        last.Source,
	}
	if !last.EOF {
		res["nextCommand"] = prependContextArgs([]string{
			"apsbx", "logs", "--sandbox", sandboxID, "--exec", execID,
			"--stream", stream, "--offset", fmt.Sprintf("%d", curOffset),
		}, ctxArgs)
	}
	return a.emitSuccess(res)
}

func (a *App) cmdHistory(ctx context.Context, cf CommonFlags, args []string) int {
	var (
		sandboxID string
		limit     int
		cursor    string
	)
	fs := a.newSubFlagSet("history", &cf)
	fs.StringVar(&sandboxID, "sandbox", "", "Required: sandbox ID")
	fs.IntVar(&limit, "limit", 20, "Page size (1..100)")
	fs.StringVar(&cursor, "cursor", "", "Optional pagination cursor")

	if ok, code := a.parseSubFlags("history", fs, args, false); !ok {
		return code
	}
	sandboxID = strings.TrimSpace(sandboxID)
	if sandboxID == "" {
		return a.emitUsageError("history", "--sandbox is required")
	}
	client, _, err := a.resolveClientAndJournal(cf)
	if err != nil {
		return a.emitUsageError("history", err.Error())
	}
	list, err := client.ListExecs(ctx, sandboxID, limit, strings.TrimSpace(cursor))
	if err != nil {
		return a.emitError("history", err, errorHint{SandboxID: sandboxID})
	}
	if list.Items == nil {
		list.Items = []apclient.SandboxExecView{}
	}
	return a.emitSuccess(map[string]any{
		"ok":         true,
		"op":         "history",
		"sandboxId":  sandboxID,
		"items":      list.Items,
		"count":      len(list.Items),
		"nextCursor": list.NextCursor,
	})
}

func (a *App) cmdKill(ctx context.Context, cf CommonFlags, args []string) int {
	var (
		sandboxID string
		execID    string
		grace     int
	)
	fs := a.newSubFlagSet("kill", &cf)
	fs.StringVar(&sandboxID, "sandbox", "", "Required: sandbox ID")
	fs.StringVar(&execID, "exec", "", "Required: exec ID")
	fs.IntVar(&grace, "grace", -1, "Optional grace period seconds (0..10)")

	if ok, code := a.parseSubFlags("kill", fs, args, false); !ok {
		return code
	}
	sandboxID = strings.TrimSpace(sandboxID)
	execID = strings.TrimSpace(execID)
	if sandboxID == "" || execID == "" {
		return a.emitUsageError("kill", "--sandbox and --exec are required")
	}
	var gracePtr *int
	if grace >= 0 {
		if grace > 10 {
			return a.emitUsageError("kill", "--grace must be in 0..10")
		}
		gracePtr = &grace
	}
	client, _, err := a.resolveClientAndJournal(cf)
	if err != nil {
		return a.emitUsageError("kill", err.Error())
	}
	view, status, err := client.KillExec(ctx, sandboxID, execID, gracePtr)
	if err != nil {
		return a.emitError("kill", err, errorHint{SandboxID: sandboxID, ExecID: execID})
	}
	return a.emitSuccess(map[string]any{
		"ok":         true,
		"op":         "kill",
		"httpStatus": status,
		"exec":       view,
	})
}

func parseExecEnv(items []string) (map[string]string, error) {
	if len(items) == 0 {
		return nil, nil
	}
	if len(items) > 64 {
		return nil, errors.New("at most 64 --env variables are allowed")
	}
	out := make(map[string]string, len(items))
	totalBytes := 0
	for _, raw := range items {
		k, v, ok := strings.Cut(raw, "=")
		if !ok || k == "" {
			return nil, fmt.Errorf("invalid --env %q: expected KEY=VALUE", raw)
		}
		if k == "HOME" || k == "TMPDIR" || strings.HasPrefix(k, "AP_") {
			return nil, fmt.Errorf("reserved env key %q cannot be overridden (HOME, TMPDIR, AP_* are forbidden)", k)
		}
		out[k] = v
		totalBytes += len(k) + len(v)
	}
	if totalBytes > 32*1024 {
		return nil, errors.New("total --env size exceeds 32 KiB limit")
	}
	return out, nil
}

func readLimitedFile(p string, limit int64) ([]byte, error) {
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return readLimitedReader(f, limit)
}

func readLimitedReader(r io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("input exceeded %d byte limit", limit)
	}
	return data, nil
}
