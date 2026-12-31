package cli

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/OutsrYingq/apsbx/internal/apclient"
)

type fakeAPServer struct {
	mu                     sync.Mutex
	expectedToken          string
	sbx                    apclient.SandboxView
	createCalls            int
	execCalls              int
	deleteCalls            int
	dropCreateReceiptOnce  bool
	unknownExecOnce        bool
	oldDaemonFiles503      bool
	corruptDownloadSHA     bool
	createByKey            map[string]apclient.SandboxView
	uploadByKey            map[string]apclient.SandboxUploadReceipt
	execByKey              map[string]apclient.SandboxExecView
	execByID               map[string]apclient.SandboxExecView
	execStdout             map[string][]byte
	files                  map[string][]byte
	exportTarFiles         map[string][]byte
	pollCountBeforeReady   int
	getSandboxCount        int
	server                 *httptest.Server
}

func newFakeAPServer(t *testing.T) *fakeAPServer {
	t.Helper()
	podUID := "pod-uid-12345"
	deadline := "2026-12-31T16:00:00Z"
	execMax := 3600
	f := &fakeAPServer{
		expectedToken: "sbx_test_caller_secret_token_xyz",
		sbx: apclient.SandboxView{
			ID:                    "11111111-1111-4111-8111-111111111111",
			State:                 "queued",
			Network:               "internet",
			ResourceProfile:       "standard",
			PodUID:                &podUID,
			CreatedAt:             "2026-12-31T14:00:00Z",
			QueueDeadlineAt:       "2026-12-31T14:05:00Z",
			DeadlineAt:            &deadline,
			IdleTimeoutSeconds:    300,
			ExecMaxTimeoutSeconds: &execMax,
			ContentAvailable:      true,
			TemplateSnapshot: apclient.SandboxTemplateSnapshot{
				Name:              "linux-dev",
				Platform:          "linux/amd64",
				ImageDigest:       "registry.example.internal/dev@sha256:" + strings.Repeat("a", 64),
				DaemonImageDigest: "registry.example.internal/daemon@sha256:" + strings.Repeat("b", 64),
				UID:               1000,
				GID:               1000,
				DefaultWorkdir:    "/work/workspace",
				CPUMillis:         2000,
				MemoryMiB:         4096,
				WorkVolumeMiB:     4096,
			},
			Labels: map[string]string{},
		},
		createByKey:          map[string]apclient.SandboxView{},
		uploadByKey:          map[string]apclient.SandboxUploadReceipt{},
		execByKey:            map[string]apclient.SandboxExecView{},
		execByID:             map[string]apclient.SandboxExecView{},
		execStdout:           map[string][]byte{},
		files:                map[string][]byte{"outputs/retest-report.txt": []byte("PASS ok pkg/demo 0.12s\n")},
		exportTarFiles:       map[string][]byte{"outputs/retest-report.txt": []byte("PASS ok pkg/demo 0.12s\n"), "outputs/fix.patch": []byte("--- a/x.go\n+++ b/x.go\n")},
		pollCountBeforeReady: 1,
	}
	f.server = httptest.NewServer(http.HandlerFunc(f.handle))
	t.Cleanup(f.server.Close)
	return f
}

func (f *fakeAPServer) writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (f *fakeAPServer) writeAPIError(w http.ResponseWriter, status int, code, msg string) {
	f.writeJSON(w, status, map[string]any{
		"error": map[string]any{
			"code":    code,
			"message": msg,
			"status":  status,
			"traceId": "tr_test_001",
		},
	})
}

func (f *fakeAPServer) handle(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if r.Header.Get("Authorization") != "Bearer "+f.expectedToken {
		f.writeAPIError(w, http.StatusUnauthorized, "UNAUTHORIZED", "invalid caller token")
		return
	}

	p := r.URL.Path
	switch {
	case r.Method == http.MethodGet && p == "/v1/sandbox/capabilities":
		f.writeJSON(w, http.StatusOK, apclient.SandboxCapabilities{
			ContractVersion:        "v1",
			CallerID:               "caller-demo",
			ModelCapabilityEnabled: false,
			AllowedNetworks:        []string{"none", "internet"},
			Quotas:                 apclient.SandboxQuotas{CallerMaxActive: 2, CallerMaxQueued: 4, GlobalMaxActive: 8, GlobalMaxQueued: 32},
			Limits: apclient.SandboxLimits{
				TTLSeconds:                  apclient.SandboxRangeLimit{Default: 1800, Min: 60, Max: 7200},
				IdleTimeoutSeconds:          apclient.SandboxRangeLimit{Default: 300, Min: 30, Max: 1800},
				ExecTimeoutSeconds:          apclient.SandboxRangeLimit{Default: 300, Min: 1, Max: 3600},
				UploadDirCompressedMaxBytes: 128 << 20,
				UploadFileMaxBytes:          128 << 20,
				ExportUncompressedMaxBytes:  256 << 20,
				ExecWaitMaxMs:               30000,
				LogSliceMaxBytes:            4 << 20,
			},
		})

	case r.Method == http.MethodGet && p == "/v1/sandbox/templates":
		f.writeJSON(w, http.StatusOK, apclient.SandboxTemplateList{
			Items: []apclient.SandboxTemplate{{
				Name:            "linux-dev",
				Platform:        "linux/amd64",
				DefaultWorkdir:  "/work/workspace",
				DefaultNetwork:  "none",
				ResourceProfile: "standard",
			}},
		})

	case r.Method == http.MethodPost && p == "/v1/sandboxes":
		f.createCalls++
		key := r.Header.Get("Idempotency-Key")
		var req apclient.SandboxCreateRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		sbx := f.sbx
		sbx.CreateKey = key
		if req.Network != "" {
			sbx.Network = req.Network
		}
		if req.Labels != nil {
			sbx.Labels = req.Labels
		}
		sbx.State = "queued"
		f.sbx = sbx
		f.createByKey[key] = sbx
		if f.dropCreateReceiptOnce {
			f.dropCreateReceiptOnce = false
			f.writeAPIError(w, http.StatusGatewayTimeout, "SANDBOX_OPERATION_UNKNOWN", "gateway timeout after persist")
			return
		}
		f.writeJSON(w, http.StatusAccepted, sbx)

	case r.Method == http.MethodGet && strings.HasPrefix(p, "/v1/sandbox/create-keys/"):
		key := strings.TrimPrefix(p, "/v1/sandbox/create-keys/")
		sbx, ok := f.createByKey[key]
		if !ok {
			f.writeAPIError(w, http.StatusNotFound, "SANDBOX_NOT_FOUND", "sandbox not found")
			return
		}
		f.writeJSON(w, http.StatusOK, apclient.SandboxCreateKeyLookup{
			CreateKey:          key,
			RequestFingerprint: "sha256:" + strings.Repeat("1", 64),
			Sandbox:            sbx,
		})

	case r.Method == http.MethodGet && p == "/v1/sandboxes/"+f.sbx.ID:
		f.getSandboxCount++
		if f.sbx.State == "queued" && f.getSandboxCount >= f.pollCountBeforeReady {
			f.sbx.State = "ready"
		}
		if f.sbx.State == "terminating" {
			reason := "deleted_by_caller"
			f.sbx.State = "terminated"
			f.sbx.TerminationReason = &reason
			f.sbx.ContentAvailable = false
		}
		f.writeJSON(w, http.StatusOK, f.sbx)

	case r.Method == http.MethodDelete && p == "/v1/sandboxes/"+f.sbx.ID:
		f.deleteCalls++
		f.sbx.State = "terminating"
		f.writeJSON(w, http.StatusAccepted, f.sbx)

	case r.Method == http.MethodPost && p == "/v1/sandboxes/"+f.sbx.ID+"/uploads":
		key := r.Header.Get("Idempotency-Key")
		raw, _ := io.ReadAll(r.Body)
		sum := sha256.Sum256(raw)
		if hex.EncodeToString(sum[:]) != r.Header.Get("X-AP-Content-SHA256") {
			f.writeAPIError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "sha256 header mismatch")
			return
		}
		src := "sandbox"
		rec := apclient.SandboxUploadReceipt{
			SandboxID:         f.sbx.ID,
			UploadKey:         key,
			RequestFingerprint: "sha256:" + strings.Repeat("2", 64),
			Mode:              r.Header.Get("X-AP-Upload-Mode"),
			Target:            r.Header.Get("X-AP-Upload-Target"),
			ContentSHA256:     hex.EncodeToString(sum[:]),
			Status:            "committed",
			Source:            &src,
			CompressedBytes:   int64(len(raw)),
			UncompressedBytes: int64(len(raw)),
			EntryCount:        1,
			ContentAvailable:  true,
		}
		f.uploadByKey[key] = rec
		f.writeJSON(w, http.StatusCreated, rec)

	case r.Method == http.MethodPost && p == "/v1/sandboxes/"+f.sbx.ID+"/execs":
		f.execCalls++
		key := r.Header.Get("Idempotency-Key")
		var req apclient.SandboxExecRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.InjectGateway {
			f.writeAPIError(w, http.StatusUnprocessableEntity, "SANDBOX_INJECT_GATEWAY_DISALLOWED", "gateway not enabled for network internet")
			return
		}
		if f.unknownExecOnce {
			f.unknownExecOnce = false
			// Record unknown in map so recover can later observe convergence.
			f.execByKey[key] = apclient.SandboxExecView{
				ExecID:    "exec-unknown-1",
				SandboxID: f.sbx.ID,
				OpKey:     key,
				Status:    "unknown",
				Source:    "sandbox",
			}
			f.writeAPIError(w, http.StatusGatewayTimeout, "SANDBOX_OPERATION_UNKNOWN", "dispatch outcome unknown")
			return
		}
		execID := fmt.Sprintf("exec-%d", f.execCalls)
		exitCode := 0
		outLog := []byte("ok pkg/demo 0.12s\n")
		if len(req.Argv) > 0 && req.Argv[0] == "fail-first" {
			exitCode = 1
			outLog = []byte("FAIL pkg/demo TestFoo expected 2 got 1\n")
		}
		view := apclient.SandboxExecView{
			ExecID:              execID,
			SandboxID:           f.sbx.ID,
			OpKey:               key,
			RequestFingerprint:  "sha256:" + strings.Repeat("3", 64),
			Cwd:                 "/work/workspace",
			TimeoutSeconds:      300,
			Status:              "running",
			Source:              "sandbox",
			ExitCode:            &exitCode,
			StdoutBytes:         int64(len(outLog)),
			StdoutRetainedBytes: int64(len(outLog)),
			ContentAvailable:    true,
		}
		f.execByID[execID] = view
		f.execByKey[key] = view
		f.execStdout[execID] = outLog
		f.writeJSON(w, http.StatusAccepted, view)

	case r.Method == http.MethodGet && strings.HasPrefix(p, "/v1/sandboxes/"+f.sbx.ID+"/exec-keys/"):
		key := strings.TrimPrefix(p, "/v1/sandboxes/"+f.sbx.ID+"/exec-keys/")
		view, ok := f.execByKey[key]
		if !ok {
			f.writeAPIError(w, http.StatusNotFound, "SANDBOX_NOT_FOUND", "not found")
			return
		}
		f.writeJSON(w, http.StatusOK, view)

	case r.Method == http.MethodGet && strings.HasPrefix(p, "/v1/sandboxes/"+f.sbx.ID+"/execs/") && strings.HasSuffix(p, "/logs"):
		trim := strings.TrimPrefix(p, "/v1/sandboxes/"+f.sbx.ID+"/execs/")
		execID := strings.TrimSuffix(trim, "/logs")
		data := f.execStdout[execID]
		sum := sha256.Sum256(data)
		w.Header().Set("X-AP-Stream", "stdout")
		w.Header().Set("X-AP-Offset", "0")
		w.Header().Set("X-AP-Next-Offset", fmt.Sprintf("%d", len(data)))
		w.Header().Set("X-AP-Total-Bytes", fmt.Sprintf("%d", len(data)))
		w.Header().Set("X-AP-Emitted-Bytes", fmt.Sprintf("%d", len(data)))
		w.Header().Set("X-AP-Truncated", "false")
		w.Header().Set("X-AP-EOF", "true")
		w.Header().Set("X-AP-Slice-SHA256", hex.EncodeToString(sum[:]))
		w.Header().Set("X-AP-Source", "sandbox")
		_, _ = w.Write(data)

	case r.Method == http.MethodGet && strings.HasPrefix(p, "/v1/sandboxes/"+f.sbx.ID+"/execs/"):
		execID := strings.TrimPrefix(p, "/v1/sandboxes/"+f.sbx.ID+"/execs/")
		view, ok := f.execByID[execID]
		if !ok {
			f.writeAPIError(w, http.StatusNotFound, "SANDBOX_NOT_FOUND", "not found")
			return
		}
		view.Status = "succeeded"
		f.execByID[execID] = view
		f.execByKey[view.OpKey] = view
		f.writeJSON(w, http.StatusOK, view)

	case r.Method == http.MethodGet && p == "/v1/sandboxes/"+f.sbx.ID+"/execs":
		var items []apclient.SandboxExecView
		for _, v := range f.execByID {
			items = append(items, v)
		}
		f.writeJSON(w, http.StatusOK, apclient.SandboxExecList{Items: items})

	case r.Method == http.MethodGet && p == "/v1/sandboxes/"+f.sbx.ID+"/files":
		if f.oldDaemonFiles503 {
			f.writeAPIError(w, http.StatusServiceUnavailable, "SANDBOX_UNAVAILABLE", "daemon does not support GET /v1/files")
			return
		}
		rel := r.URL.Query().Get("path")
		data, ok := f.files[rel]
		if !ok {
			f.writeAPIError(w, http.StatusNotFound, "SANDBOX_PATH_NOT_FOUND", "path not found")
			return
		}
		sum := sha256.Sum256(data)
		shaHex := hex.EncodeToString(sum[:])
		if f.corruptDownloadSHA {
			shaHex = strings.Repeat("f", 64)
		}
		w.Header().Set("Content-Length", fmt.Sprintf("%d", len(data)))
		w.Header().Set("X-AP-Content-SHA256", shaHex)
		w.Header().Set("X-AP-Source", "sandbox")
		_, _ = w.Write(data)

	case r.Method == http.MethodPost && p == "/v1/sandboxes/"+f.sbx.ID+"/exports":
		f.writeMultipartExport(w)

	default:
		f.writeAPIError(w, http.StatusNotFound, "SANDBOX_NOT_FOUND", "sandbox not found")
	}
}

func (f *fakeAPServer) writeMultipartExport(w http.ResponseWriter) {
	var tarBuf bytes.Buffer
	gw := gzip.NewWriter(&tarBuf)
	tw := tar.NewWriter(gw)
	entries := []apclient.SandboxExportManifestEntry{
		{Path: "outputs", Kind: "directory", Size: 0, Mode: "0755"},
	}
	_ = tw.WriteHeader(&tar.Header{Name: "outputs", Typeflag: tar.TypeDir, Mode: 0o755})

	var totalUncomp int64
	for name, body := range f.exportTarFiles {
		_ = tw.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(body))})
		_, _ = tw.Write(body)
		sum := sha256.Sum256(body)
		entries = append(entries, apclient.SandboxExportManifestEntry{
			Path:   name,
			Kind:   "file",
			Size:   int64(len(body)),
			Mode:   "0644",
			SHA256: hex.EncodeToString(sum[:]),
		})
		totalUncomp += int64(len(body))
	}
	_ = tw.Close()
	_ = gw.Close()

	archiveBytes := tarBuf.Bytes()
	archSum := sha256.Sum256(archiveBytes)
	manifest := apclient.SandboxExportManifest{
		ManifestVersion:   "v1",
		Complete:          true,
		Source:            "sandbox",
		SandboxID:         f.sbx.ID,
		PodUID:            *f.sbx.PodUID,
		ExportedAt:        "2026-12-31T14:05:00Z",
		ArchiveSHA256:     hex.EncodeToString(archSum[:]),
		ArchiveBytes:      int64(len(archiveBytes)),
		UncompressedBytes: totalUncomp,
		EntryCount:        len(entries),
		Entries:           entries,
	}
	mRaw, _ := json.Marshal(manifest)

	const boundary = "apsbx-test-boundary"
	w.Header().Set("Content-Type", "multipart/mixed; boundary="+boundary)
	w.Header().Set("X-AP-Export-Format", "multipart-tar-gzip-v1")
	w.Header().Set("X-AP-Source", "sandbox")
	w.Header().Set("Cache-Control", "no-store")
	fmt.Fprintf(w, "--%s\r\n", boundary)
	fmt.Fprint(w, "Content-Type: application/gzip\r\n")
	fmt.Fprint(w, "Content-Disposition: attachment; name=\"archive\"; filename=\"export.tar.gz\"\r\n\r\n")
	_, _ = w.Write(archiveBytes)
	fmt.Fprintf(w, "\r\n--%s\r\n", boundary)
	fmt.Fprint(w, "Content-Type: application/json\r\n")
	fmt.Fprint(w, "Content-Disposition: attachment; name=\"manifest\"; filename=\"manifest.json\"\r\n\r\n")
	_, _ = w.Write(mRaw)
	fmt.Fprintf(w, "\r\n--%s--\r\n", boundary)
}

func runCLI(t *testing.T, env map[string]string, args ...string) (int, map[string]any, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	app := &App{
		Stdout: &stdout,
		Stderr: &stderr,
		Stdin:  bytes.NewReader(nil),
		Getenv: func(k string) string { return env[k] },
		Now:    time.Now,
	}
	code := app.Run(context.Background(), args)
	var parsed map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &parsed); err != nil {
		t.Fatalf("stdout is not valid JSON for args %v (code=%d): %v\nraw stdout=%q\nstderr=%q", args, code, err, stdout.String(), stderr.String())
	}
	return code, parsed, stderr.String()
}

func TestEndToEndHappyPathAndRetestWorkflow(t *testing.T) {
	fake := newFakeAPServer(t)
	stateDir := t.TempDir()
	env := map[string]string{
		"AP_BASE_URL":          fake.server.URL,
		"AP_SANDBOX_TOKEN":     fake.expectedToken,
		"AP_SANDBOX_STATE_DIR": stateDir,
	}

	// 1. doctor & templates
	code, out, _ := runCLI(t, env, "doctor")
	if code != ExitOK || out["ok"] != true {
		t.Fatalf("doctor failed: code=%d out=%v", code, out)
	}
	code, out, _ = runCLI(t, env, "templates")
	if code != ExitOK || out["count"].(float64) != 1 {
		t.Fatalf("templates failed: code=%d out=%v", code, out)
	}

	// 2. create --wait
	code, out, _ = runCLI(t, env, "create", "--template", "linux-dev", "--network", "internet", "--label", "task=go-test", "--wait")
	if code != ExitOK || out["ok"] != true {
		t.Fatalf("create failed: code=%d out=%v", code, out)
	}
	sbxObj := out["sandbox"].(map[string]any)
	sbxID := sbxObj["id"].(string)
	if sbxObj["state"] != "ready" {
		t.Fatalf("expected ready state after --wait, got %v", sbxObj["state"])
	}

	// 3. upload --dry-run and actual upload (verifying .env excluded)
	projDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(projDir, "main.go"), []byte("package main\n"), 0o644)
	_ = os.WriteFile(filepath.Join(projDir, ".env"), []byte("TOP_SECRET=1\n"), 0o644)

	code, out, _ = runCLI(t, env, "upload", "--src", projDir, "--dry-run")
	if code != ExitOK || out["dryRun"] != true {
		t.Fatalf("upload dry-run failed: code=%d out=%v", code, out)
	}
	code, out, _ = runCLI(t, env, "upload", "--sandbox", sbxID, "--src", projDir, "--dest", "/work/workspace")
	if code != ExitOK || out["ok"] != true {
		t.Fatalf("upload failed: code=%d out=%v", code, out)
	}

	// 4. First exec fails remotely (exitCode=1) -> CLI STILL exits 0 with structured exitCode=1 + log preview
	code, out, _ = runCLI(t, env, "exec", "--sandbox", sbxID, "--cwd", "/work/workspace", "--wait", "--", "fail-first")
	if code != ExitOK || out["ok"] != true {
		t.Fatalf("expected CLI exit 0 on remote non-zero exitCode, got code=%d out=%v", code, out)
	}
	execObj := out["exec"].(map[string]any)
	if execObj["exitCode"].(float64) != 1 || execObj["source"] != "sandbox" {
		t.Fatalf("unexpected exec view: %v", execObj)
	}
	preview := out["logPreview"].(map[string]any)
	stdoutPrev := preview["stdout"].(map[string]any)
	if !strings.Contains(stdoutPrev["text"].(string), "FAIL pkg/demo") {
		t.Fatalf("expected failure log preview, got %v", stdoutPrev)
	}

	// 5. Re-test in SAME sandbox succeeds
	code, out, _ = runCLI(t, env, "exec", "--sandbox", sbxID, "--cwd", "/work/workspace", "--wait", "--", "go", "test", "./...")
	if code != ExitOK || out["exec"].(map[string]any)["exitCode"].(float64) != 0 {
		t.Fatalf("retest exec failed: code=%d out=%v", code, out)
	}

	// 6. Download verified report + no-overwrite guard
	dlOut := filepath.Join(t.TempDir(), "retest-report.txt")
	code, out, _ = runCLI(t, env, "download", "--sandbox", sbxID, "--remote", "outputs/retest-report.txt", "--out", dlOut)
	if code != ExitOK || out["ok"] != true {
		t.Fatalf("download failed: code=%d out=%v", code, out)
	}
	code, out, _ = runCLI(t, env, "download", "--sandbox", sbxID, "--remote", "outputs/retest-report.txt", "--out", dlOut)
	if code != ExitIntegrityIO || out["errorCode"] != "LOCAL_FILE_EXISTS" {
		t.Fatalf("expected LOCAL_FILE_EXISTS without --overwrite, got code=%d out=%v", code, out)
	}

	// 7. Export verified directory
	expDir := filepath.Join(t.TempDir(), "exported")
	code, out, _ = runCLI(t, env, "export", "--sandbox", sbxID, "--path", "outputs", "--out-dir", expDir)
	if code != ExitOK || out["ok"] != true {
		t.Fatalf("export failed: code=%d out=%v", code, out)
	}
	if _, err := os.Stat(filepath.Join(expDir, "outputs", "fix.patch")); err != nil {
		t.Fatalf("expected exported fix.patch: %v", err)
	}

	// 8. Delete --wait confirms termination
	code, out, _ = runCLI(t, env, "delete", "--sandbox", sbxID, "--wait")
	if code != ExitOK || out["confirmed"] != true {
		t.Fatalf("delete --wait failed: code=%d out=%v", code, out)
	}
}

func TestLostReceiptRecoveryAndNoSecretLeakInJournal(t *testing.T) {
	fake := newFakeAPServer(t)
	stateDir := t.TempDir()
	env := map[string]string{
		"AP_BASE_URL":          fake.server.URL,
		"AP_SANDBOX_TOKEN":     fake.expectedToken,
		"AP_SANDBOX_STATE_DIR": stateDir,
	}

	// 1. Create POST gets 504 after persisting on server -> CLI recovers via GET /create-keys without 2nd POST
	fake.dropCreateReceiptOnce = true
	code, out, _ := runCLI(t, env, "create", "--template", "linux-dev", "--network", "none", "--key", "cr_lost_01")
	if code != ExitOK || fake.createCalls != 1 {
		t.Fatalf("expected transparent read-only create recovery with 1 POST, code=%d calls=%d out=%v", code, fake.createCalls, out)
	}
	sbxID := out["sandbox"].(map[string]any)["id"].(string)

	// 2. Exec POST returns 504 SANDBOX_OPERATION_UNKNOWN and GET returns status=unknown -> MUST exit 10, retrySafe=false, 1 POST only
	fake.unknownExecOnce = true
	stdinFile := filepath.Join(t.TempDir(), "prompt.txt")
	const secretPrompt = "SUPER_SECRET_PROMPT_DO_NOT_PERSIST"
	_ = os.WriteFile(stdinFile, []byte(secretPrompt), 0o600)

	code, out, _ = runCLI(t, env,
		"exec", "--sandbox", sbxID, "--key", "ex_lost_01",
		"--env", "MY_API_SECRET=NEVER_IN_JOURNAL",
		"--stdin-file", stdinFile,
		"--", "sh", "-lc", "echo hi",
	)
	if code != ExitUnknown || out["category"] != "unknown" || out["retrySafe"] != false {
		t.Fatalf("expected ExitUnknown with retrySafe=false, got code=%d out=%v", code, out)
	}
	if fake.execCalls != 1 {
		t.Fatalf("CLI must NOT replay POST on unknown outcome; execCalls=%d", fake.execCalls)
	}
	nextCmd := out["nextCommand"].([]any)
	if len(nextCmd) < 5 || nextCmd[1] != "recover" || nextCmd[4] != "--exec-key" {
		t.Fatalf("unexpected nextCommand: %v", nextCmd)
	}

	// Verify local journal contains zero secrets (no bearer token, no stdin prompt, no env secret).
	err := filepath.WalkDir(stateDir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		raw, _ := os.ReadFile(p)
		txt := string(raw)
		for _, forbidden := range []string{fake.expectedToken, secretPrompt, "NEVER_IN_JOURNAL"} {
			if strings.Contains(txt, forbidden) {
				t.Errorf("journal file %s leaked sensitive value %q!", p, forbidden)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	// 3. Simulate CP convergence and verify `apsbx recover --sandbox ... --exec-key ...` recovers cleanly
	fake.mu.Lock()
	ex := fake.execByKey["ex_lost_01"]
	ex.Status = "succeeded"
	zero := 0
	ex.ExitCode = &zero
	fake.execByKey["ex_lost_01"] = ex
	fake.mu.Unlock()

	code, out, _ = runCLI(t, env, "recover", "--sandbox", sbxID, "--exec-key", "ex_lost_01")
	if code != ExitOK || out["exec"].(map[string]any)["status"] != "succeeded" {
		t.Fatalf("recover --exec-key failed: code=%d out=%v", code, out)
	}

	code, out, _ = runCLI(t, env, "recover", "--list")
	if code != ExitOK || out["count"].(float64) < 2 {
		t.Fatalf("recover --list failed: code=%d out=%v", code, out)
	}
}

func TestDownloadFailurePreservesSandboxAndOldDaemonSuggestsExport(t *testing.T) {
	fake := newFakeAPServer(t)
	env := map[string]string{
		"AP_BASE_URL":          fake.server.URL,
		"AP_SANDBOX_TOKEN":     fake.expectedToken,
		"AP_SANDBOX_STATE_DIR": t.TempDir(),
	}

	// 1. Corrupt SHA on download -> ExitIntegrityIO, sandboxPreserved=true, ZERO DELETE calls
	fake.corruptDownloadSHA = true
	dlPath := filepath.Join(t.TempDir(), "report.txt")
	code, out, _ := runCLI(t, env, "download", "--sandbox", fake.sbx.ID, "--remote", "outputs/retest-report.txt", "--out", dlPath)
	if code != ExitIntegrityIO || out["sandboxPreserved"] != true || out["deadlineAt"] == "" {
		t.Fatalf("expected ExitIntegrityIO with sandboxPreserved and deadlineAt, got code=%d out=%v", code, out)
	}
	if fake.deleteCalls != 0 {
		t.Fatalf("download failure must NEVER call DELETE; deleteCalls=%d", fake.deleteCalls)
	}

	// 2. Old daemon 503 on GET /files -> explicit nextAction=use_export with export command
	fake.corruptDownloadSHA = false
	fake.oldDaemonFiles503 = true
	code, out, _ = runCLI(t, env, "download", "--sandbox", fake.sbx.ID, "--remote", "outputs/retest-report.txt", "--out", dlPath)
	if code != ExitConflictLimit || out["nextAction"] != "use_export" {
		t.Fatalf("expected nextAction=use_export on old daemon 503, got code=%d out=%v", code, out)
	}
}

func TestSecurityGuardsReservedEnvGatewayAndNoTokenFlag(t *testing.T) {
	fake := newFakeAPServer(t)
	env := map[string]string{
		"AP_BASE_URL":          fake.server.URL,
		"AP_SANDBOX_TOKEN":     fake.expectedToken,
		"AP_SANDBOX_STATE_DIR": t.TempDir(),
	}

	// --token flag must not exist
	code, _, _ := runCLI(t, env, "doctor", "--token", "should-fail")
	if code != ExitInvalidArg {
		t.Fatalf("expected ExitInvalidArg when passing --token flag, got %d", code)
	}

	// Reserved env HOME and AP_* must be rejected locally before POST
	code, _, _ = runCLI(t, env, "exec", "--sandbox", fake.sbx.ID, "--env", "AP_GATEWAY_TOKEN=x", "--", "true")
	if code != ExitInvalidArg {
		t.Fatalf("expected ExitInvalidArg for AP_* env, got %d", code)
	}
	code, _, _ = runCLI(t, env, "exec", "--sandbox", fake.sbx.ID, "--env", "HOME=/tmp", "--", "true")
	if code != ExitInvalidArg {
		t.Fatalf("expected ExitInvalidArg for HOME env, got %d", code)
	}

	// Requesting injectGateway on non-gateway sandbox returns ExitAuthForbidden with doctor hint
	code, out, _ := runCLI(t, env, "exec", "--sandbox", fake.sbx.ID, "--inject-gateway", "--", "true")
	if code != ExitAuthForbidden || out["errorCode"] != "SANDBOX_INJECT_GATEWAY_DISALLOWED" {
		t.Fatalf("expected ExitAuthForbidden on injectGateway disallowed, got code=%d out=%v", code, out)
	}

	// Wrong token returns ExitAuthForbidden (401)
	badEnv := map[string]string{"AP_BASE_URL": fake.server.URL, "AP_SANDBOX_TOKEN": "wrong-token"}
	code, out, _ = runCLI(t, badEnv, "doctor")
	if code != ExitAuthForbidden || out["errorCode"] != "UNAUTHORIZED" {
		t.Fatalf("expected ExitAuthForbidden on 401, got code=%d out=%v", code, out)
	}
}

func TestSkillInstallAndStatus(t *testing.T) {
	// 1. skill list reports unified apsbx skill and its embedded reference modules
	code, out, _ := runCLI(t, map[string]string{}, "skill", "list")
	if code != ExitOK || out["skill"] != "apsbx" || out["count"].(float64) < 10 {
		t.Fatalf("skill list expected unified apsbx skill with modular refs: code=%d out=%v", code, out)
	}

	// 2. skill install installs unified apsbx/ under <root>/apsbx
	skillRoot := t.TempDir()
	code, out, _ = runCLI(t, map[string]string{}, "skill", "install", "--dir", skillRoot)
	if code != ExitOK || out["ok"] != true {
		t.Fatalf("skill install failed: code=%d out=%v", code, out)
	}
	mdPath := filepath.Join(skillRoot, "apsbx", "SKILL.md")
	raw, err := os.ReadFile(mdPath)
	if err != nil {
		t.Fatalf("expected installed %s: %v", mdPath, err)
	}
	// Guard against accidental triggering on ordinary local tasks
	if !strings.Contains(string(raw), "Do NOT use") {
		t.Error("unified SKILL.md missing explicit negative trigger boundary ('Do NOT use')")
	}
	for _, ref := range []string{
		"references/decision-guide.md",
		"references/parallel-and-multi-agent.md",
		"references/images.md",
		"references/workflow-remote-agent.md",
		"references/workflow-direct-exec.md",
		"references/setup.md",
		"references/recovery.md",
	} {
		if _, err := os.Stat(filepath.Join(skillRoot, "apsbx", filepath.FromSlash(ref))); err != nil {
			t.Errorf("expected embedded reference %s: %v", ref, err)
		}
	}

	code, out, _ = runCLI(t, map[string]string{}, "skill", "status", "--dir", skillRoot)
	if code != ExitOK || out["installed"] != true {
		t.Fatalf("skill status expected installed=true: code=%d out=%v", code, out)
	}

	// 3. Legacy split skill directories are detected without deleting them, and cleaned only with --prune-legacy
	legacyDir := filepath.Join(skillRoot, "apsbx-remote-agent")
	_ = os.MkdirAll(legacyDir, 0o755)
	_ = os.WriteFile(filepath.Join(legacyDir, "SKILL.md"), []byte("old"), 0o644)

	code, out, _ = runCLI(t, map[string]string{}, "skill", "status", "--dir", skillRoot)
	if code != ExitOK || len(out["legacySkillsDetected"].([]any)) != 1 {
		t.Fatalf("expected legacy skill detection, got code=%d out=%v", code, out)
	}
	// Without --prune-legacy, install preserves legacy dir
	code, out, _ = runCLI(t, map[string]string{}, "skill", "install", "--dir", skillRoot)
	if code != ExitOK || len(out["legacySkillsDetected"].([]any)) != 1 {
		t.Fatalf("install without --prune-legacy must not delete legacy dir: code=%d out=%v", code, out)
	}
	// With --prune-legacy, legacy dir is removed cleanly
	code, out, _ = runCLI(t, map[string]string{}, "skill", "install", "--dir", skillRoot, "--prune-legacy")
	if code != ExitOK || len(out["prunedLegacy"].([]any)) != 1 {
		t.Fatalf("install --prune-legacy failed: code=%d out=%v", code, out)
	}
	if _, err := os.Stat(legacyDir); !os.IsNotExist(err) {
		t.Fatal("expected legacy directory to be pruned")
	}

	// 4. Modify SKILL.md and ensure reinstall refuses without --overwrite
	_ = os.WriteFile(mdPath, []byte("custom user edit\n"), 0o644)
	code, out, _ = runCLI(t, map[string]string{}, "skill", "install", "--dir", skillRoot)
	if code != ExitIntegrityIO || out["errorCode"] != "LOCAL_FILE_EXISTS" {
		t.Fatalf("expected overwrite refusal on modified skill, got code=%d out=%v", code, out)
	}

	// 5. With --overwrite it updates cleanly
	code, out, _ = runCLI(t, map[string]string{}, "skill", "install", "--dir", skillRoot, "--overwrite")
	if code != ExitOK || out["ok"] != true {
		t.Fatalf("skill install --overwrite failed: code=%d out=%v", code, out)
	}
}

func TestOpenAPIBaselineSnapshotHasAll15Endpoints(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "contracts", "ap-sandbox-openapi-v2.72.yaml"))
	if err != nil {
		t.Fatalf("read OpenAPI snapshot: %v", err)
	}
	txt := string(raw)
	requiredPaths := []string{
		"/v1/sandbox/capabilities:",
		"/v1/sandbox/templates:",
		"/v1/sandbox/templates/{name}:",
		"/v1/sandbox/create-keys/{createKey}:",
		"/v1/sandboxes:",
		"/v1/sandboxes/{sandboxId}:",
		"/v1/sandboxes/{sandboxId}/uploads:",
		"/v1/sandboxes/{sandboxId}/upload-keys/{uploadKey}:",
		"/v1/sandboxes/{sandboxId}/exports:",
		"/v1/sandboxes/{sandboxId}/files:",
		"/v1/sandboxes/{sandboxId}/execs:",
		"/v1/sandboxes/{sandboxId}/execs/{execId}:",
		"/v1/sandboxes/{sandboxId}/exec-keys/{opKey}:",
		"/v1/sandboxes/{sandboxId}/execs/{execId}/kill:",
		"/v1/sandboxes/{sandboxId}/execs/{execId}/logs:",
	}
	for _, p := range requiredPaths {
		if !strings.Contains(txt, p) {
			t.Errorf("OpenAPI snapshot missing expected path %q", p)
		}
	}
}
