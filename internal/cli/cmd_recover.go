package cli

import (
	"context"
	"strings"

	"github.com/OutsrYingq/apsbx/internal/journal"
)

func (a *App) cmdRecover(ctx context.Context, cf CommonFlags, args []string) int {
	var (
		listLocal  bool
		allCallers bool
		sandboxID  string
		createKey  string
		uploadKey  string
		execKey    string
	)
	fs := a.newSubFlagSet("recover", &cf)
	fs.BoolVar(&listLocal, "list", false, "List local recovery journal entries for current AP_BASE_URL + caller scope")
	fs.BoolVar(&allCallers, "all-callers", false, "With --list, scan all local caller scopes for the target baseUrl (offline inspection / key rotation)")
	fs.StringVar(&sandboxID, "sandbox", "", "Sandbox ID (required with --upload-key/--exec-key; optional filter with --list)")
	fs.StringVar(&createKey, "create-key", "", "Read-only lookup by create Idempotency-Key")
	fs.StringVar(&uploadKey, "upload-key", "", "Read-only lookup by upload Idempotency-Key")
	fs.StringVar(&execKey, "exec-key", "", "Read-only lookup by exec Idempotency-Key (opKey)")

	if ok, code := a.parseSubFlags("recover", fs, args, false); !ok {
		return code
	}

	modes := 0
	if listLocal {
		modes++
	}
	if createKey != "" {
		modes++
	}
	if uploadKey != "" {
		modes++
	}
	if execKey != "" {
		modes++
	}
	if modes != 1 {
		return a.emitUsageError("recover", "specify exactly one of --list, --create-key, --upload-key, or --exec-key")
	}
	if allCallers && !listLocal {
		return a.emitUsageError("recover", "--all-callers can only be used with --list")
	}

	if listLocal {
		// By default require a resolvable caller token so unreadable/missing credentials NEVER
		// silently widen recovery listing to all local callers. Require explicit --all-callers for offline broad inspection.
		conn, connErr := a.resolveConnection(cf, !allCallers)
		if connErr != nil {
			if !allCallers {
				return a.emitUsageError("recover", connErr.Error()+" (or pass --all-callers to inspect all local caller scopes offline)")
			}
			return a.emitUsageError("recover", connErr.Error())
		}
		stateDir := strings.TrimSpace(cf.StateDir)
		if stateDir == "" {
			stateDir = strings.TrimSpace(a.Getenv("AP_SANDBOX_STATE_DIR"))
		}
		store, err := journal.Open(stateDir)
		if err != nil {
			return a.emitError("recover", err, errorHint{ContextArgs: cf.contextArgs()})
		}
		callerScope := ""
		if !allCallers {
			callerScope = journal.CallerScopeFromToken(conn.Token)
		}
		records, err := store.List(conn.BaseURL, callerScope)
		if err != nil {
			return a.emitError("recover", err, errorHint{ContextArgs: cf.contextArgs()})
		}
		sandboxID = strings.TrimSpace(sandboxID)
		if sandboxID != "" {
			filtered := make([]journal.Record, 0, len(records))
			for _, rec := range records {
				if rec.SandboxID == sandboxID {
					filtered = append(filtered, rec)
				}
			}
			records = filtered
		}
		if records == nil {
			records = []journal.Record{}
		}
		out := map[string]any{
			"ok":         true,
			"op":         "recover",
			"journalDir": store.RootDir(),
			"baseUrl":    strings.TrimRight(conn.BaseURL, "/"),
			"allCallers": allCallers,
			"records":    records,
			"count":      len(records),
		}
		if callerScope != "" {
			out["callerScope"] = callerScope
		}
		if sandboxID != "" {
			out["sandboxId"] = sandboxID
		}
		return a.emitSuccess(out)
	}

	client, store, err := a.resolveClientAndJournal(cf)
	if err != nil {
		return a.emitUsageError("recover", err.Error())
	}

	switch {
	case createKey != "":
		if err := journal.ValidateKey(createKey); err != nil {
			return a.emitUsageError("recover", err.Error())
		}
		res, err := client.GetSandboxByCreateKey(ctx, createKey)
		if err != nil {
			return a.emitError("recover", err, errorHint{CreateKey: createKey})
		}
		_ = store.Put(journal.Record{
			BaseURL:    client.BaseURL(),
			OpType:     "create",
			Key:        createKey,
			SandboxID:  res.Sandbox.ID,
			LastStatus: res.Sandbox.State,
		})
		return a.emitSuccess(map[string]any{
			"ok":                 true,
			"op":                 "recover",
			"kind":               "create",
			"createKey":          res.CreateKey,
			"requestFingerprint": res.RequestFingerprint,
			"sandbox":            res.Sandbox,
		})

	case uploadKey != "":
		sandboxID = strings.TrimSpace(sandboxID)
		if sandboxID == "" {
			return a.emitUsageError("recover", "--sandbox is required with --upload-key")
		}
		if err := journal.ValidateKey(uploadKey); err != nil {
			return a.emitUsageError("recover", err.Error())
		}
		rec, err := client.GetUploadByKey(ctx, sandboxID, uploadKey)
		if err != nil {
			return a.emitError("recover", err, errorHint{SandboxID: sandboxID, UploadKey: uploadKey})
		}
		_ = store.Put(journal.Record{
			BaseURL:       client.BaseURL(),
			OpType:        "upload",
			Key:           uploadKey,
			SandboxID:     sandboxID,
			Target:        rec.Mode + ":" + rec.Target,
			ContentSHA256: rec.ContentSHA256,
			LastStatus:    rec.Status,
		})
		return a.emitSuccess(map[string]any{
			"ok":      true,
			"op":      "recover",
			"kind":    "upload",
			"receipt": rec,
		})

	default:
		sandboxID = strings.TrimSpace(sandboxID)
		if sandboxID == "" {
			return a.emitUsageError("recover", "--sandbox is required with --exec-key")
		}
		if err := journal.ValidateKey(execKey); err != nil {
			return a.emitUsageError("recover", err.Error())
		}
		view, err := client.GetExecByKey(ctx, sandboxID, execKey)
		if err != nil {
			return a.emitError("recover", err, errorHint{SandboxID: sandboxID, OpKey: execKey})
		}
		_ = store.Put(journal.Record{
			BaseURL:    client.BaseURL(),
			OpType:     "exec",
			Key:        execKey,
			SandboxID:  sandboxID,
			ExecID:     view.ExecID,
			LastStatus: view.Status,
		})
		out := map[string]any{
			"ok":   true,
			"op":   "recover",
			"kind": "exec",
			"exec": view,
		}
		if !view.IsTerminal() && view.Status != "unknown" {
			out["nextCommand"] = prependContextArgs([]string{"apsbx", "wait", "--sandbox", sandboxID, "--exec", view.ExecID}, cf.contextArgs())
		}
		return a.emitSuccess(out)
	}
}
