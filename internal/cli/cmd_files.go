package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/OutsrYingq/apsbx/internal/apclient"
	"github.com/OutsrYingq/apsbx/internal/archive"
	"github.com/OutsrYingq/apsbx/internal/journal"
)

func (a *App) cmdUpload(ctx context.Context, cf CommonFlags, args []string) int {
	var (
		sandboxID            string
		srcDir               string
		srcFile              string
		dest                 string
		dryRun               bool
		includeIgnored       bool
		noDefaultExcludes    bool
		uploadKey            string
		onlyFlag             stringListFlag
		includesFlag         stringListFlag
		excludesFlag         stringListFlag
		maxCompressedBytes   int64
		maxUncompressedBytes int64
	)
	fs := a.newSubFlagSet("upload", &cf)
	fs.StringVar(&sandboxID, "sandbox", "", "Sandbox ID (required unless --dry-run)")
	fs.StringVar(&srcDir, "src", "", "Local directory to pack and upload atomically")
	fs.StringVar(&srcFile, "file", "", "Local single regular file to upload")
	fs.StringVar(&dest, "dest", "", "Remote target path (/work/workspace or /work/inputs/...)")
	fs.BoolVar(&dryRun, "dry-run", false, "Inspect local packing scope and exclusions without uploading")
	fs.BoolVar(&includeIgnored, "include-ignored", false, "Do not apply .gitignore rules (default secret exclusions still apply unless --no-default-excludes)")
	fs.BoolVar(&noDefaultExcludes, "no-default-excludes", false, "Disable default secret/cache exclusions (use with caution)")
	fs.StringVar(&uploadKey, "key", "", "Optional explicit Idempotency-Key for upload")
	fs.Var(&onlyFlag, "only", "Repeatable relative path/prefix restricting upload strictly to these subtrees (still enforces --exclude and secret exclusions)")
	fs.Var(&includesFlag, "include", "Repeatable relative path/prefix to un-ignore (.gitignore/caches); exact file path allows overriding a default exclusion (never overrides --exclude)")
	fs.Var(&excludesFlag, "exclude", "Repeatable relative pattern to exclude (highest precedence)")
	fs.Int64Var(&maxCompressedBytes, "max-compressed-bytes", archive.DefaultMaxUploadCompressedBytes, "Local compressed upload limit check (bytes)")
	fs.Int64Var(&maxUncompressedBytes, "max-uncompressed-bytes", archive.DefaultMaxUploadUncompressedBytes, "Local uncompressed upload limit check (bytes)")

	if ok, code := a.parseSubFlags("upload", fs, args, false); !ok {
		return code
	}

	srcDir = strings.TrimSpace(srcDir)
	srcFile = strings.TrimSpace(srcFile)
	if (srcDir == "" && srcFile == "") || (srcDir != "" && srcFile != "") {
		return a.emitUsageError("upload", "specify exactly one of --src <dir> or --file <path>")
	}

	mode := "directory"
	if srcFile != "" {
		mode = "file"
	}
	dest = strings.TrimSpace(dest)
	if mode == "directory" && dest == "" {
		dest = "/work/workspace"
	}
	normDest, err := validateUploadDest(mode, dest)
	if err != nil {
		return a.emitUsageError("upload", err.Error())
	}

	// Single-file or directory local preparation
	if mode == "directory" {
		packRes, err := archive.PackDir(srcDir, archive.PackOptions{
			DisableDefaultExcludes: noDefaultExcludes,
			DisableGitignore:       includeIgnored,
			Only:                   onlyFlag,
			Includes:               includesFlag,
			Excludes:               excludesFlag,
			DryRun:                 dryRun,
			MaxCompressedBytes:     maxCompressedBytes,
			MaxUncompressedBytes:   maxUncompressedBytes,
		})
		if err != nil {
			return a.emitUsageError("upload", err.Error())
		}
		if dryRun {
			return a.emitSuccess(map[string]any{
				"ok":      true,
				"op":      "upload",
				"dryRun":  true,
				"mode":    "directory",
				"src":     srcDir,
				"dest":    normDest,
				"summary": packRes,
			})
		}
		defer os.Remove(packRes.ArchivePath)

		return a.sendUpload(ctx, cf, sandboxID, uploadKey, "directory", normDest, packRes.ArchivePath, packRes.CompressedBytes, packRes.SHA256, &packRes)
	}

	// Single file mode (explicitly specified file is never silently filtered out).
	size, shaHex, err := archive.HashFile(srcFile, apclient.MaxSingleFileBytes)
	if err != nil {
		return a.emitUsageError("upload", err.Error())
	}
	if dryRun {
		return a.emitSuccess(map[string]any{
			"ok":     true,
			"op":     "upload",
			"dryRun": true,
			"mode":   "file",
			"file":   srcFile,
			"dest":   normDest,
			"bytes":  size,
			"sha256": shaHex,
		})
	}
	return a.sendUpload(ctx, cf, sandboxID, uploadKey, "file", normDest, srcFile, size, shaHex, nil)
}

func (a *App) sendUpload(ctx context.Context, cf CommonFlags, sandboxID, uploadKey, mode, target, payloadPath string, contentLength int64, shaHex string, packSummary *archive.PackResult) int {
	sandboxID = strings.TrimSpace(sandboxID)
	if sandboxID == "" {
		return a.emitUsageError("upload", "--sandbox is required")
	}
	client, store, err := a.resolveClientAndJournal(cf)
	if err != nil {
		return a.emitUsageError("upload", err.Error())
	}
	if uploadKey == "" {
		uploadKey, err = journal.GenerateKey("up")
		if err != nil {
			return a.emitError("upload", err, errorHint{SandboxID: sandboxID})
		}
	} else if err := journal.ValidateKey(uploadKey); err != nil {
		return a.emitUsageError("upload", err.Error())
	}

	rec := journal.Record{
		BaseURL:       client.BaseURL(),
		OpType:        "upload",
		Key:           uploadKey,
		SandboxID:     sandboxID,
		Target:        fmt.Sprintf("%s:%s", mode, target),
		ContentSHA256: shaHex,
		LastStatus:    "pending_send",
	}
	if err := store.Put(rec); err != nil {
		return a.emitError("upload", fmt.Errorf("persist upload key before send: %w", err), errorHint{SandboxID: sandboxID, UploadKey: uploadKey})
	}

	a.progressf(cf.Quiet, "uploading %s (%d bytes) to %s...", mode, contentLength, target)

	var receipt apclient.SandboxUploadReceipt
	var status int
	for attempt := 0; attempt < 3; attempt++ {
		f, openErr := os.Open(payloadPath)
		if openErr != nil {
			return a.emitError("upload", fmt.Errorf("open upload payload: %w", openErr), errorHint{SandboxID: sandboxID, UploadKey: uploadKey})
		}
		receipt, status, err = client.Upload(ctx, sandboxID, uploadKey, mode, target, shaHex, contentLength, f)
		_ = f.Close()
		if err == nil {
			break
		}
		var apiErr *apclient.APIError
		if errors.As(err, &apiErr) && apiErr.IsBusy() && attempt < 2 && apiErr.RetryAfterSeconds > 0 && apiErr.RetryAfterSeconds <= 10 {
			a.progressf(cf.Quiet, "sandbox busy, retrying same uploadKey in %ds...", apiErr.RetryAfterSeconds)
			if sleepErr := sleepContext(ctx, time.Duration(apiErr.RetryAfterSeconds)*time.Second); sleepErr != nil {
				err = sleepErr
				break
			}
			continue
		}
		break
	}

	if err != nil && shouldInspectByKeyOnError(err) {
		if got, getErr := client.GetUploadByKey(ctx, sandboxID, uploadKey); getErr == nil && got.Status == "committed" {
			receipt = got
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
		return a.emitError("upload", err, errorHint{
			SandboxID:     sandboxID,
			UploadKey:     uploadKey,
			MutatingWrite: true,
			ContextArgs:   cf.contextArgs(),
		})
	}

	rec.LastStatus = receipt.Status
	_ = store.Put(rec)

	out := map[string]any{
		"ok":         true,
		"op":         "upload",
		"httpStatus": status,
		"uploadKey":  uploadKey,
		"receipt":    receipt,
	}
	if packSummary != nil {
		out["localPack"] = packSummary
	}
	return a.emitSuccess(out)
}

func (a *App) cmdDownload(ctx context.Context, cf CommonFlags, args []string) int {
	var (
		sandboxID  string
		remotePath string
		outPath    string
		overwrite  bool
	)
	fs := a.newSubFlagSet("download", &cf)
	fs.StringVar(&sandboxID, "sandbox", "", "Required: sandbox ID")
	fs.StringVar(&remotePath, "remote", "", "Required: path relative to /work (e.g. outputs/report.txt)")
	fs.StringVar(&outPath, "out", "", "Required: local destination file path")
	fs.BoolVar(&overwrite, "overwrite", false, "Allow overwriting an existing local file")

	if ok, code := a.parseSubFlags("download", fs, args, false); !ok {
		return code
	}
	sandboxID = strings.TrimSpace(sandboxID)
	remotePath = strings.TrimSpace(remotePath)
	outPath = strings.TrimSpace(outPath)
	if sandboxID == "" || remotePath == "" || outPath == "" {
		return a.emitUsageError("download", "--sandbox, --remote, and --out are required")
	}
	if err := validateWorkRelPath(remotePath, true); err != nil {
		return a.emitUsageError("download", fmt.Sprintf("invalid --remote %q: %v", remotePath, err))
	}

	client, _, err := a.resolveClientAndJournal(cf)
	if err != nil {
		return a.emitUsageError("download", err.Error())
	}

	a.progressf(cf.Quiet, "downloading %s from sandbox %s...", remotePath, sandboxID)
	res, err := client.DownloadFile(ctx, sandboxID, remotePath, outPath, overwrite, apclient.MaxSingleFileBytes)
	if err != nil {
		// Best-effort read-only inspect to report deadlineAt without ever deleting the sandbox.
		deadlineAt := ""
		if sbx, sErr := client.GetSandbox(ctx, sandboxID); sErr == nil && sbx.DeadlineAt != nil {
			deadlineAt = *sbx.DeadlineAt
		}
		return a.emitError("download", err, errorHint{
			SandboxID:        sandboxID,
			SandboxPreserved: true,
			DeadlineAt:       deadlineAt,
			RemotePath:       remotePath,
			OutDir:           filepath.Dir(outPath),
			ContextArgs:      cf.contextArgs(),
		})
	}

	return a.emitSuccess(map[string]any{
		"ok":        true,
		"op":        "download",
		"sandboxId": sandboxID,
		"remote":    remotePath,
		"file":      res,
	})
}

func (a *App) cmdExport(ctx context.Context, cf CommonFlags, args []string) int {
	var (
		sandboxID            string
		outDir               string
		archiveOnly          bool
		archiveOut           string
		manifestOut          string
		overwrite            bool
		expectedPod          string
		maxUncompressedBytes int64
		pathsFlag            stringListFlag
		excludesFlag         stringListFlag
	)
	fs := a.newSubFlagSet("export", &cf)
	fs.StringVar(&sandboxID, "sandbox", "", "Required: sandbox ID")
	fs.Var(&pathsFlag, "path", "Repeatable path relative to /work (workspace, inputs, outputs or subpaths)")
	fs.Var(&excludesFlag, "exclude", "Repeatable exclude rule relative to /work")
	fs.StringVar(&outDir, "out-dir", "", "Local directory to extract verified files into (required unless --archive-only)")
	fs.BoolVar(&archiveOnly, "archive-only", false, "Save verified tar.gz (and optional manifest) without extracting")
	fs.StringVar(&archiveOut, "archive-out", "", "Destination .tar.gz path when --archive-only is set")
	fs.StringVar(&manifestOut, "manifest-out", "", "Optional destination path to save verified manifest JSON")
	fs.BoolVar(&overwrite, "overwrite", false, "Allow overwriting existing local files")
	fs.StringVar(&expectedPod, "pod-uid", "", "Optional expected podUid (defaults to live GET /v1/sandboxes/{id})")
	fs.Int64Var(&maxUncompressedBytes, "max-uncompressed-bytes", archive.DefaultMaxExportUncompressedBytes, "Max uncompressed export bytes allowed locally (default: 512 MiB)")

	if ok, code := a.parseSubFlags("export", fs, args, false); !ok {
		return code
	}
	sandboxID = strings.TrimSpace(sandboxID)
	if sandboxID == "" {
		return a.emitUsageError("export", "--sandbox is required")
	}
	if len(pathsFlag) == 0 {
		return a.emitUsageError("export", "at least one --path is required")
	}
	for _, p := range pathsFlag {
		if err := validateWorkRelPath(p, false); err != nil {
			return a.emitUsageError("export", fmt.Sprintf("invalid --path %q: %v", p, err))
		}
	}
	if archiveOnly {
		if strings.TrimSpace(archiveOut) == "" {
			return a.emitUsageError("export", "--archive-out is required when --archive-only is set")
		}
	} else if strings.TrimSpace(outDir) == "" {
		return a.emitUsageError("export", "--out-dir is required unless --archive-only is set")
	}

	client, _, err := a.resolveClientAndJournal(cf)
	if err != nil {
		return a.emitUsageError("export", err.Error())
	}

	// Read-only inspect before export to pin expectedPodUID and capture deadlineAt for failure reporting.
	deadlineAt := ""
	expectedPod = strings.TrimSpace(expectedPod)
	if sbx, sErr := client.GetSandbox(ctx, sandboxID); sErr == nil {
		if expectedPod == "" && sbx.PodUID != nil {
			expectedPod = strings.TrimSpace(*sbx.PodUID)
		}
		if sbx.DeadlineAt != nil {
			deadlineAt = *sbx.DeadlineAt
		}
	}
	podUIDVerified := expectedPod != ""

	// Pre-check archive-out / manifest-out overwrite before streaming.
	if !overwrite {
		if archiveOnly {
			if _, err := os.Lstat(archiveOut); err == nil {
				return a.emitError("export", fmt.Errorf("%w: %s", apclient.ErrLocalExists, archiveOut), errorHint{SandboxID: sandboxID, SandboxPreserved: true, DeadlineAt: deadlineAt, ContextArgs: cf.contextArgs()})
			}
		}
		if manifestOut != "" {
			if _, err := os.Lstat(manifestOut); err == nil {
				return a.emitError("export", fmt.Errorf("%w: %s", apclient.ErrLocalExists, manifestOut), errorHint{SandboxID: sandboxID, SandboxPreserved: true, DeadlineAt: deadlineAt, ContextArgs: cf.contextArgs()})
			}
		}
	}

	tmpDir := ""
	if archiveOnly {
		tmpDir = filepath.Dir(archiveOut)
	}
	a.progressf(cf.Quiet, "exporting %v from sandbox %s...", []string(pathsFlag), sandboxID)
	expRes, err := client.Export(ctx, sandboxID, expectedPod, apclient.SandboxExportRequest{
		Paths:   pathsFlag,
		Exclude: excludesFlag,
		Format:  "tar+gzip",
	}, tmpDir, apclient.MaxExportArchiveBytes)
	if err != nil {
		return a.emitError("export", err, errorHint{
			SandboxID:        sandboxID,
			SandboxPreserved: true,
			DeadlineAt:       deadlineAt,
			ContextArgs:      cf.contextArgs(),
		})
	}
	cleanupArchive := true
	defer func() {
		if cleanupArchive {
			_ = os.Remove(expRes.ArchivePath)
		}
	}()

	extractRes, err := archive.VerifyAndExtractExport(expRes.ArchivePath, expRes.Manifest, archive.ExtractOptions{
		OutDir:               outDir,
		Overwrite:            overwrite,
		ArchiveOnly:          archiveOnly,
		MaxUncompressedBytes: maxUncompressedBytes,
	})
	if err != nil {
		return a.emitError("export", err, errorHint{
			SandboxID:        sandboxID,
			SandboxPreserved: true,
			DeadlineAt:       deadlineAt,
			ContextArgs:      cf.contextArgs(),
		})
	}

	if archiveOnly {
		if err := os.MkdirAll(filepath.Dir(archiveOut), 0o755); err != nil {
			return a.emitError("export", err, errorHint{SandboxID: sandboxID, SandboxPreserved: true, DeadlineAt: deadlineAt, ContextArgs: cf.contextArgs()})
		}
		if err := apclient.CommitTempFile(expRes.ArchivePath, archiveOut, overwrite, 0o644); err != nil {
			return a.emitError("export", err, errorHint{SandboxID: sandboxID, SandboxPreserved: true, DeadlineAt: deadlineAt, ContextArgs: cf.contextArgs()})
		}
		cleanupArchive = false
	}

	if manifestOut != "" {
		if err := writeBytesAtomic(manifestOut, expRes.ManifestRaw, overwrite); err != nil {
			return a.emitError("export", err, errorHint{SandboxID: sandboxID, SandboxPreserved: true, DeadlineAt: deadlineAt, ContextArgs: cf.contextArgs()})
		}
	}

	out := map[string]any{
		"ok":                true,
		"op":                "export",
		"sandboxId":         sandboxID,
		"podUid":            expRes.Manifest.PodUID,
		"podUidVerified":    podUIDVerified,
		"source":            expRes.Manifest.Source,
		"archiveBytes":      expRes.ArchiveBytes,
		"archiveSha256":     expRes.ArchiveSHA256,
		"uncompressedBytes": expRes.Manifest.UncompressedBytes,
		"entryCount":        expRes.Manifest.EntryCount,
		"extraction":        extractRes,
	}
	if !podUIDVerified {
		out["warning"] = "pre-export sandbox lookup did not provide expected podUid; verified non-empty manifest podUid only"
	}
	if archiveOnly {
		out["archiveOut"] = archiveOut
	} else {
		out["outDir"] = outDir
	}
	if manifestOut != "" {
		out["manifestOut"] = manifestOut
	}
	return a.emitSuccess(out)
}

func validateUploadDest(mode, dest string) (string, error) {
	if dest == "" || !strings.HasPrefix(dest, "/") || strings.Contains(dest, "\\") || strings.ContainsRune(dest, 0) || strings.Contains(dest, "//") {
		return "", fmt.Errorf("invalid --dest %q: must be canonical absolute POSIX path", dest)
	}
	trimmed := strings.TrimSuffix(dest, "/")
	if trimmed == "" {
		return "", fmt.Errorf("invalid --dest %q", dest)
	}
	for _, seg := range strings.Split(strings.TrimPrefix(trimmed, "/"), "/") {
		if seg == "" || seg == "." || seg == ".." {
			return "", fmt.Errorf("invalid --dest %q: dot segments forbidden", dest)
		}
	}
	if mode == "directory" {
		if trimmed == "/work/workspace" || strings.HasPrefix(trimmed, "/work/inputs/") {
			return trimmed, nil
		}
		return "", fmt.Errorf("invalid directory --dest %q: must be /work/workspace or /work/inputs/<subpath>", dest)
	}
	if strings.HasPrefix(trimmed, "/work/workspace/") || strings.HasPrefix(trimmed, "/work/inputs/") {
		return trimmed, nil
	}
	return "", fmt.Errorf("invalid file --dest %q: must be /work/workspace/<subpath> or /work/inputs/<subpath>", dest)
}

func validateWorkRelPath(p string, requireSubpath bool) error {
	if err := archive.ValidateSafeArchivePath(p); err != nil {
		return err
	}
	if len(p) > 1024 {
		return errors.New("path exceeds 1024 bytes")
	}
	parts := strings.Split(p, "/")
	if len(parts) > 64 {
		return errors.New("path exceeds 64 segments")
	}
	switch parts[0] {
	case "workspace", "inputs", "outputs":
	default:
		return fmt.Errorf("path must start with workspace, inputs, or outputs (relative to /work, got %q)", p)
	}
	if requireSubpath && len(parts) < 2 {
		return fmt.Errorf("file path %q must point to a file beneath workspace/, inputs/, or outputs/", p)
	}
	_ = path.Clean(p)
	return nil
}

func writeBytesAtomic(dst string, data []byte, overwrite bool) error {
	if !overwrite {
		if _, err := os.Lstat(dst); err == nil {
			return fmt.Errorf("%w: %s", apclient.ErrLocalExists, dst)
		}
	}
	dir := filepath.Dir(dst)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".apsbx-out-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		_ = tmp.Close()
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := apclient.CommitTempFile(tmpPath, dst, overwrite, 0o644); err != nil {
		return err
	}
	cleanup = false
	return nil
}
