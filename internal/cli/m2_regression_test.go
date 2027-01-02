package cli

import (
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

	"github.com/OutsrYingq/apsbx/internal/apclient"
)

func TestBusyQueueFullRetrySameKeyAndWriteFencedDelete(t *testing.T) {
	var mu sync.Mutex
	var seenCreateKeys []string
	var seenUploadKeys []string
	var seenExecKeys []string
	writeFenced := false
	deletedWhileFenced := false
	sbxID := "22222222-2222-4222-8222-222222222222"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		writeErr := func(status int, code, msg string, retryAfter string) {
			if retryAfter != "" {
				w.Header().Set("Retry-After", retryAfter)
			}
			w.WriteHeader(status)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error": map[string]any{"code": code, "message": msg, "status": status, "traceId": "tr_m2"},
			})
		}

		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/sandboxes":
			seenCreateKeys = append(seenCreateKeys, r.Header.Get("Idempotency-Key"))
			if len(seenCreateKeys) == 1 {
				writeErr(http.StatusTooManyRequests, "SANDBOX_QUEUE_FULL", "queue full", "1")
				return
			}
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(apclient.SandboxView{
				ID: sbxID, CreateKey: r.Header.Get("Idempotency-Key"), State: "ready", Network: "none",
			})

		case r.Method == http.MethodPost && r.URL.Path == "/v1/sandboxes/"+sbxID+"/uploads":
			seenUploadKeys = append(seenUploadKeys, r.Header.Get("Idempotency-Key"))
			_, _ = io.Copy(io.Discard, r.Body)
			if len(seenUploadKeys) == 1 {
				writeErr(http.StatusConflict, "SANDBOX_BUSY", "busy", "1")
				return
			}
			src := "sandbox"
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(apclient.SandboxUploadReceipt{
				SandboxID: sbxID, UploadKey: r.Header.Get("Idempotency-Key"), Mode: "file",
				Target: r.Header.Get("X-AP-Upload-Target"), ContentSHA256: r.Header.Get("X-AP-Content-SHA256"),
				Status: "committed", Source: &src, ContentAvailable: true,
			})

		case r.Method == http.MethodPost && r.URL.Path == "/v1/sandboxes/"+sbxID+"/execs":
			seenExecKeys = append(seenExecKeys, r.Header.Get("Idempotency-Key"))
			if writeFenced {
				writeErr(http.StatusConflict, "SANDBOX_WRITE_FENCED", "write fenced", "")
				return
			}
			if len(seenExecKeys) == 1 {
				writeErr(http.StatusConflict, "SANDBOX_BUSY", "busy", "1")
				return
			}
			zero := 0
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(apclient.SandboxExecView{
				ExecID: "ex-1", SandboxID: sbxID, OpKey: r.Header.Get("Idempotency-Key"),
				Status: "succeeded", Source: "sandbox", ExitCode: &zero, ContentAvailable: true,
			})

		case r.Method == http.MethodDelete && r.URL.Path == "/v1/sandboxes/"+sbxID:
			if writeFenced {
				deletedWhileFenced = true
			}
			reason := "deleted_by_caller"
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(apclient.SandboxView{
				ID: sbxID, State: "terminated", TerminationReason: &reason, WriteFenced: writeFenced,
			})

		default:
			writeErr(http.StatusNotFound, "SANDBOX_NOT_FOUND", "not found", "")
		}
	}))
	defer srv.Close()

	env := map[string]string{
		"AP_BASE_URL":          srv.URL,
		"AP_SANDBOX_TOKEN":     "tok-m2",
		"AP_SANDBOX_STATE_DIR": t.TempDir(),
	}

	// 1. 429 SANDBOX_QUEUE_FULL retries with EXACT same createKey
	code, out, _ := runCLI(t, env, "create", "--template", "linux-dev", "--network", "none")
	if code != ExitOK || out["ok"] != true {
		t.Fatalf("create retry failed: code=%d out=%v", code, out)
	}
	if len(seenCreateKeys) != 2 || seenCreateKeys[0] != seenCreateKeys[1] {
		t.Fatalf("expected 2 create attempts with identical key, got %v", seenCreateKeys)
	}

	// 2. 409 SANDBOX_BUSY retries upload with EXACT same uploadKey
	tmpFile := filepath.Join(t.TempDir(), "patch.txt")
	_ = os.WriteFile(tmpFile, []byte("patch-data\n"), 0o644)
	code, out, _ = runCLI(t, env, "upload", "--sandbox", sbxID, "--file", tmpFile, "--dest", "/work/inputs/patch.txt")
	if code != ExitOK || out["ok"] != true {
		t.Fatalf("upload retry failed: code=%d out=%v", code, out)
	}
	if len(seenUploadKeys) != 2 || seenUploadKeys[0] != seenUploadKeys[1] {
		t.Fatalf("expected 2 upload attempts with identical key, got %v", seenUploadKeys)
	}

	// 3. 409 SANDBOX_BUSY retries exec with EXACT same opKey
	code, out, _ = runCLI(t, env, "exec", "--sandbox", sbxID, "--", "true")
	if code != ExitOK || out["ok"] != true {
		t.Fatalf("exec retry failed: code=%d out=%v", code, out)
	}
	if len(seenExecKeys) != 2 || seenExecKeys[0] != seenExecKeys[1] {
		t.Fatalf("expected 2 exec attempts with identical key, got %v", seenExecKeys)
	}

	// 4. 409 SANDBOX_WRITE_FENCED blocks exec with writeFenced=true, retrySafe=false, while DELETE succeeds
	mu.Lock()
	writeFenced = true
	mu.Unlock()
	code, out, _ = runCLI(t, env, "exec", "--sandbox", sbxID, "--key", "ex_fenced", "--", "true")
	if code != ExitConflictLimit || out["writeFenced"] != true || out["retrySafe"] != false {
		t.Fatalf("expected writeFenced conflict, got code=%d out=%v", code, out)
	}
	code, out, _ = runCLI(t, env, "delete", "--sandbox", sbxID)
	if code != ExitOK || !deletedWhileFenced {
		t.Fatalf("expected delete to succeed while writeFenced, code=%d deleted=%t out=%v", code, deletedWhileFenced, out)
	}
}

func TestSlowUploadInterruptReturnsUnknownAndNeverReplaysNewKey(t *testing.T) {
	var mu sync.Mutex
	uploadPosts := 0
	uploadStatus := "unknown"
	sbxID := "33333333-3333-4333-8333-333333333333"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/sandboxes/"+sbxID+"/uploads":
			uploadPosts++
			_, _ = io.Copy(io.Discard, r.Body)
			w.WriteHeader(http.StatusGatewayTimeout)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error": map[string]any{"code": "SANDBOX_OPERATION_UNKNOWN", "message": "proxy timeout", "status": 504},
			})
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1/sandboxes/"+sbxID+"/upload-keys/"):
			key := strings.TrimPrefix(r.URL.Path, "/v1/sandboxes/"+sbxID+"/upload-keys/")
			src := "sandbox"
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(apclient.SandboxUploadReceipt{
				SandboxID: sbxID, UploadKey: key, Mode: "file", Target: "/work/inputs/big.bin",
				Status: uploadStatus, Source: &src, ContentAvailable: true,
			})
		}
	}))
	defer srv.Close()

	env := map[string]string{
		"AP_BASE_URL":          srv.URL,
		"AP_SANDBOX_TOKEN":     "tok-m2",
		"AP_SANDBOX_STATE_DIR": t.TempDir(),
	}
	f := filepath.Join(t.TempDir(), "big.bin")
	_ = os.WriteFile(f, []byte("payload-bytes"), 0o644)

	code, out, _ := runCLI(t, env, "upload", "--sandbox", sbxID, "--file", f, "--dest", "/work/inputs/big.bin", "--key", "up_slow_01")
	if code != ExitUnknown || out["retrySafe"] != false || uploadPosts != 1 {
		t.Fatalf("expected ExitUnknown with 1 POST only, code=%d posts=%d out=%v", code, uploadPosts, out)
	}
	nextCmd := out["nextCommand"].([]any)
	if len(nextCmd) < 5 || nextCmd[1] != "recover" || nextCmd[4] != "--upload-key" {
		t.Fatalf("unexpected recover nextCommand: %v", nextCmd)
	}

	// Once server converges to committed, recover --upload-key succeeds read-only.
	mu.Lock()
	uploadStatus = "committed"
	mu.Unlock()
	code, out, _ = runCLI(t, env, "recover", "--sandbox", sbxID, "--upload-key", "up_slow_01")
	if code != ExitOK || out["receipt"].(map[string]any)["status"] != "committed" || uploadPosts != 1 {
		t.Fatalf("recover --upload-key failed: code=%d posts=%d out=%v", code, uploadPosts, out)
	}
}

func TestLogsMultiSlicePaginationAndGone410(t *testing.T) {
	fullLog := []byte("chunk-one|chunk-two|chunk-three")
	goneMode := false
	sbxID := "44444444-4444-4444-8444-444444444444"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if goneMode {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusGone)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error": map[string]any{"code": "SANDBOX_CONTENT_UNAVAILABLE", "message": "sandbox terminated", "status": 410},
			})
			return
		}
		var off int64
		_, _ = fmt.Sscan(r.URL.Query().Get("offset"), &off)
		var maxB int64 = 10
		if raw := r.URL.Query().Get("maxBytes"); raw != "" {
			_, _ = fmt.Sscan(raw, &maxB)
		}
		end := off + maxB
		if end > int64(len(fullLog)) {
			end = int64(len(fullLog))
		}
		slice := fullLog[off:end]
		sum := sha256.Sum256(slice)
		w.Header().Set("X-AP-Stream", "stdout")
		w.Header().Set("X-AP-Offset", fmt.Sprintf("%d", off))
		w.Header().Set("X-AP-Next-Offset", fmt.Sprintf("%d", end))
		w.Header().Set("X-AP-Total-Bytes", fmt.Sprintf("%d", len(fullLog)))
		w.Header().Set("X-AP-Emitted-Bytes", fmt.Sprintf("%d", len(fullLog)))
		w.Header().Set("X-AP-Truncated", "false")
		w.Header().Set("X-AP-EOF", fmt.Sprintf("%t", end == int64(len(fullLog))))
		w.Header().Set("X-AP-Slice-SHA256", hex.EncodeToString(sum[:]))
		w.Header().Set("X-AP-Source", "sandbox")
		_, _ = w.Write(slice)
	}))
	defer srv.Close()

	env := map[string]string{"AP_BASE_URL": srv.URL, "AP_SANDBOX_TOKEN": "tok"}
	outFile := filepath.Join(t.TempDir(), "full.log")
	code, out, _ := runCLI(t, env, "logs", "--sandbox", sbxID, "--exec", "ex-1", "--max-bytes", "10", "--out", outFile)
	if code != ExitOK || out["slices"].(float64) != 4 || out["bytesWritten"].(float64) != float64(len(fullLog)) {
		t.Fatalf("multi-slice logs --out failed: code=%d out=%v", code, out)
	}
	got, err := os.ReadFile(outFile)
	if err != nil || string(got) != string(fullLog) {
		t.Fatalf("log file mismatch: got=%q err=%v", string(got), err)
	}

	// 410 SANDBOX_CONTENT_UNAVAILABLE maps cleanly to ExitGone (6)
	goneMode = true
	code, out, _ = runCLI(t, env, "logs", "--sandbox", sbxID, "--exec", "ex-1")
	if code != ExitGone || out["category"] != "gone" {
		t.Fatalf("expected ExitGone on 410, got code=%d out=%v", code, out)
	}
}

func TestParallelMultiAgentCLIJournalIsolation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		zero := 0
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(apclient.SandboxExecView{
			ExecID: "ex-" + r.Header.Get("Idempotency-Key"),
			OpKey:  r.Header.Get("Idempotency-Key"),
			Status: "succeeded", Source: "sandbox", ExitCode: &zero,
		})
	}))
	defer srv.Close()

	stateDir := t.TempDir()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			env := map[string]string{
				"AP_BASE_URL":          srv.URL,
				"AP_SANDBOX_TOKEN":     "tok-parallel",
				"AP_SANDBOX_STATE_DIR": stateDir,
			}
			sbx := fmt.Sprintf("55555555-5555-4555-8555-%012d", idx)
			code, out, _ := runCLI(t, env, "exec", "--sandbox", sbx, "--", "echo", fmt.Sprintf("%d", idx))
			if code != ExitOK || out["ok"] != true {
				t.Errorf("worker %d failed: code=%d out=%v", idx, code, out)
			}
		}(i)
	}
	wg.Wait()

	// Without token, default recover --list fails closed (never silently widens to all local callers).
	code, _, _ := runCLI(t, map[string]string{"AP_BASE_URL": srv.URL, "AP_SANDBOX_STATE_DIR": stateDir}, "recover", "--list")
	if code != ExitInvalidArg {
		t.Fatalf("expected ExitInvalidArg when token is missing without --all-callers, got %d", code)
	}

	// With matching token, recover --list returns the 8 records for this caller.
	code, out, _ := runCLI(t, map[string]string{
		"AP_BASE_URL":          srv.URL,
		"AP_SANDBOX_TOKEN":     "tok-parallel",
		"AP_SANDBOX_STATE_DIR": stateDir,
	}, "recover", "--list")
	if code != ExitOK || out["count"].(float64) != 8 {
		t.Fatalf("expected 8 isolated parallel journal records, got code=%d out=%v", code, out)
	}

	// Explicit --all-callers allows offline inspection without token.
	code, out, _ = runCLI(t, map[string]string{"AP_BASE_URL": srv.URL, "AP_SANDBOX_STATE_DIR": stateDir}, "recover", "--list", "--all-callers")
	if code != ExitOK || out["count"].(float64) != 8 || out["allCallers"] != true {
		t.Fatalf("expected 8 records with --all-callers, got code=%d out=%v", code, out)
	}
}

func TestProfileCLIAndPrecedenceAndSkillTargets(t *testing.T) {
	fake := newFakeAPServer(t)
	cfgPath := filepath.Join(t.TempDir(), "profiles.json")
	stateDir := t.TempDir()

	// 1. profile set --default
	code, out, _ := runCLI(t, map[string]string{"AP_SANDBOX_CONFIG": cfgPath},
		"profile", "set", "--name", "staging",
		"--base-url", fake.server.URL,
		"--token-env", "STAGING_SBX_TOKEN",
		"--default-template", "linux-dev",
		"--default",
	)
	if code != ExitOK || out["defaultProfile"] != "staging" {
		t.Fatalf("profile set failed: code=%d out=%v", code, out)
	}

	// 2. doctor works using default profile WITHOUT AP_BASE_URL or AP_SANDBOX_TOKEN set
	code, out, _ = runCLI(t, map[string]string{
		"AP_SANDBOX_CONFIG":    cfgPath,
		"AP_SANDBOX_STATE_DIR": stateDir,
		"STAGING_SBX_TOKEN":    fake.expectedToken,
	}, "doctor")
	if code != ExitOK || out["ok"] != true {
		t.Fatalf("doctor via default profile failed: code=%d out=%v", code, out)
	}

	// 3. create inherits defaultTemplate from profile when --template omitted
	code, out, _ = runCLI(t, map[string]string{
		"AP_SANDBOX_CONFIG":    cfgPath,
		"AP_SANDBOX_STATE_DIR": stateDir,
		"STAGING_SBX_TOKEN":    fake.expectedToken,
	}, "create", "--network", "none")
	if code != ExitOK || out["ok"] != true {
		t.Fatalf("create via profile defaultTemplate failed: code=%d out=%v", code, out)
	}

	// 4. Explicit missing --profile fails closed
	code, _, _ = runCLI(t, map[string]string{"AP_SANDBOX_CONFIG": cfgPath, "STAGING_SBX_TOKEN": fake.expectedToken},
		"doctor", "--profile", "nonexistent")
	if code != ExitInvalidArg {
		t.Fatalf("expected ExitInvalidArg on missing --profile, got %d", code)
	}

	// 5. profile list and remove
	code, out, _ = runCLI(t, map[string]string{"AP_SANDBOX_CONFIG": cfgPath}, "profile", "list")
	if code != ExitOK || out["count"].(float64) != 1 {
		t.Fatalf("profile list failed: code=%d out=%v", code, out)
	}
	code, out, _ = runCLI(t, map[string]string{"AP_SANDBOX_CONFIG": cfgPath}, "profile", "remove", "--name", "staging")
	if code != ExitOK || out["removed"] != "staging" {
		t.Fatalf("profile remove failed: code=%d out=%v", code, out)
	}

	// 6. Skill target resolution validates all supported targets and rejects mutual exclusion
	for _, tgt := range []string{"agents", "codex", "omp", "pi", "claude"} {
		dir, resolved, err := resolveSkillRoot(tgt, "")
		if err != nil || resolved != tgt || !strings.HasSuffix(filepath.ToSlash(dir), "/skills") {
			t.Errorf("resolveSkillRoot(%q) = (%q, %q, %v)", tgt, dir, resolved, err)
		}
	}
	if _, _, err := resolveSkillRoot("codex", "/tmp/custom"); err == nil {
		t.Error("expected error when both --target and --dir specified")
	}
	if _, _, err := resolveSkillRoot("unknown-host", ""); err == nil {
		t.Error("expected error on unknown --target")
	}
}

func TestConcurrentCreateSingleJournalRecordCallerIsolationAndSandboxFilter(t *testing.T) {
	var mu sync.Mutex
	seq := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodPost && r.URL.Path == "/v1/sandboxes" {
			seq++
			id := fmt.Sprintf("66666666-6666-4666-8666-%012d", seq)
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(apclient.SandboxView{
				ID:        id,
				CreateKey: r.Header.Get("Idempotency-Key"),
				State:     "ready",
				Network:   "none",
			})
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	stateDir := t.TempDir()
	const tokA = "sbx_secret_caller_alpha_token_111"
	const tokB = "sbx_secret_caller_beta_token_222"

	var wg sync.WaitGroup
	sbxIDsA := make([]string, 3)
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			env := map[string]string{
				"AP_BASE_URL":          srv.URL,
				"AP_SANDBOX_TOKEN":     tokA,
				"AP_SANDBOX_STATE_DIR": stateDir,
			}
			code, out, _ := runCLI(t, env, "create", "--template", "linux-dev", "--network", "none")
			if code != ExitOK || out["ok"] != true {
				t.Errorf("caller A create %d failed: code=%d out=%v", idx, code, out)
				return
			}
			sbxIDsA[idx] = out["sandbox"].(map[string]any)["id"].(string)
		}(i)
	}
	wg.Wait()

	// Caller B creates 1 sandbox against the same AP_BASE_URL & shared stateDir.
	envB := map[string]string{
		"AP_BASE_URL":          srv.URL,
		"AP_SANDBOX_TOKEN":     tokB,
		"AP_SANDBOX_STATE_DIR": stateDir,
	}
	code, out, _ := runCLI(t, envB, "create", "--template", "linux-dev", "--network", "none")
	if code != ExitOK || out["ok"] != true {
		t.Fatalf("caller B create failed: code=%d out=%v", code, out)
	}

	// 1. Caller A sees ONLY its 3 create records (no ghost pending_send, no Caller B leak).
	envA := map[string]string{
		"AP_BASE_URL":          srv.URL,
		"AP_SANDBOX_TOKEN":     tokA,
		"AP_SANDBOX_STATE_DIR": stateDir,
	}
	code, out, _ = runCLI(t, envA, "recover", "--list")
	if code != ExitOK || out["count"].(float64) != 3 {
		t.Fatalf("expected exactly 3 create records for caller A (no pending_send ghosts, no caller B bleed), got code=%d out=%v", code, out)
	}
	for _, raw := range out["records"].([]any) {
		rec := raw.(map[string]any)
		if rec["sandboxId"] == "" || rec["sandboxId"] == nil || rec["lastStatus"] == "pending_send" {
			t.Fatalf("unexpected ghost or empty sandboxId record: %v", rec)
		}
	}

	// 2. Caller B sees ONLY its 1 create record.
	code, out, _ = runCLI(t, envB, "recover", "--list")
	if code != ExitOK || out["count"].(float64) != 1 {
		t.Fatalf("expected exactly 1 record for caller B, got code=%d out=%v", code, out)
	}

	// 3. recover --list --sandbox <id> filters cleanly to that single sandbox.
	targetSbx := sbxIDsA[0]
	code, out, _ = runCLI(t, envA, "recover", "--list", "--sandbox", targetSbx)
	if code != ExitOK || out["count"].(float64) != 1 || out["sandboxId"] != targetSbx {
		t.Fatalf("expected 1 filtered record for sandbox %s, got code=%d out=%v", targetSbx, code, out)
	}

	// 4. recover --list resolves baseUrl and tokenEnv from active profile when AP_BASE_URL is unset.
	cfgPath := filepath.Join(t.TempDir(), "profiles.json")
	code, _, _ = runCLI(t, map[string]string{"AP_SANDBOX_CONFIG": cfgPath},
		"profile", "set", "--name", "p-a", "--base-url", srv.URL, "--token-env", "TOK_A_ENV", "--default")
	if code != ExitOK {
		t.Fatalf("profile set failed: code=%d", code)
	}
	code, out, _ = runCLI(t, map[string]string{
		"AP_SANDBOX_CONFIG":    cfgPath,
		"AP_SANDBOX_STATE_DIR": stateDir,
		"TOK_A_ENV":            tokA,
	}, "recover", "--list")
	if code != ExitOK || out["count"].(float64) != 3 {
		t.Fatalf("expected recover --list via profile to find 3 caller A records, got code=%d out=%v", code, out)
	}

	// 5. Never persist raw caller tokens anywhere in journal filenames or JSON bodies.
	err := filepath.WalkDir(stateDir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if strings.Contains(p, tokA) || strings.Contains(p, tokB) {
			t.Errorf("journal path leaked raw token: %s", p)
		}
		if !d.IsDir() {
			raw, _ := os.ReadFile(p)
			body := string(raw)
			if strings.Contains(body, tokA) || strings.Contains(body, tokB) {
				t.Errorf("journal file %s leaked raw token", p)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestProfileCredentialBindingPreventsCrossPlatformTokenLeak(t *testing.T) {
	var mu sync.Mutex
	stagingGotAuth := ""
	prodGotAuth := ""

	newSrv := func(callerID string, recordAuth *string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			*recordAuth = r.Header.Get("Authorization")
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(apclient.SandboxCapabilities{
				ContractVersion: "v1",
				CallerID:        callerID,
				AllowedNetworks: []string{"none"},
			})
		}))
	}

	stagingSrv := newSrv("caller-staging", &stagingGotAuth)
	defer stagingSrv.Close()
	prodSrv := newSrv("caller-prod", &prodGotAuth)
	defer prodSrv.Close()

	cfgPath := filepath.Join(t.TempDir(), "profiles.json")
	prodTokFile := filepath.Join(t.TempDir(), "prod.token")
	_ = os.WriteFile(prodTokFile, []byte("tok_prod_secret\n"), 0o600)

	runCLI(t, map[string]string{"AP_SANDBOX_CONFIG": cfgPath},
		"profile", "set", "--name", "staging", "--base-url", stagingSrv.URL, "--token-env", "STAGING_TOK", "--default")
	runCLI(t, map[string]string{"AP_SANDBOX_CONFIG": cfgPath},
		"profile", "set", "--name", "prod", "--base-url", prodSrv.URL, "--token-file", prodTokFile)

	// 1. Stale AP_BASE_URL=staging MUST NOT hijack `--profile prod` and leak prod token to staging!
	code, out, _ := runCLI(t, map[string]string{
		"AP_SANDBOX_CONFIG": cfgPath,
		"AP_BASE_URL":       stagingSrv.URL,
		"STAGING_TOK":       "tok_staging_secret",
	}, "doctor", "--profile", "prod")
	if code != ExitOK || out["baseUrl"] != prodSrv.URL {
		t.Fatalf("expected --profile prod to target prodSrv, got code=%d out=%v", code, out)
	}
	if stagingGotAuth != "" || prodGotAuth != "Bearer tok_prod_secret" {
		t.Fatalf("credential leak! stagingGotAuth=%q prodGotAuth=%q", stagingGotAuth, prodGotAuth)
	}

	// 2. Explicit `--profile prod --base-url <staging>` without explicit token MUST fail closed before any HTTP request.
	stagingGotAuth, prodGotAuth = "", ""
	code, _, _ = runCLI(t, map[string]string{
		"AP_SANDBOX_CONFIG": cfgPath,
	}, "doctor", "--profile", "prod", "--base-url", stagingSrv.URL)
	if code != ExitInvalidArg || stagingGotAuth != "" || prodGotAuth != "" {
		t.Fatalf("expected fail-closed ExitInvalidArg and zero HTTP calls, got code=%d staging=%q prod=%q", code, stagingGotAuth, prodGotAuth)
	}

	// 3. Explicit `--token-env OVERRIDE_TOK` MUST NOT be shadowed by profile's tokenFile.
	code, _, _ = runCLI(t, map[string]string{
		"AP_SANDBOX_CONFIG": cfgPath,
		"OVERRIDE_TOK":      "tok_override_explicit",
	}, "doctor", "--profile", "prod", "--token-env", "OVERRIDE_TOK")
	if code != ExitOK || prodGotAuth != "Bearer tok_override_explicit" {
		t.Fatalf("expected explicit --token-env to override profile tokenFile, got code=%d prodGotAuth=%q", code, prodGotAuth)
	}
}

func TestDownloadTimeoutIsNotWriteFencedAndRunningLogsSnapshotSucceeds(t *testing.T) {
	sbxID := "77777777-7777-4777-8777-777777777777"
	logChunk := []byte("running-line-1\n")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/sandboxes/"+sbxID+"/files":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusGatewayTimeout)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error": map[string]any{
					"code":    "SANDBOX_OPERATION_UNKNOWN",
					"message": "file download timed out; discard partial data and retry the download",
					"status":  504,
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/sandboxes/"+sbxID:
			dl := "2027-01-02T16:00:00Z"
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(apclient.SandboxView{ID: sbxID, State: "ready", DeadlineAt: &dl})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/sandboxes/"+sbxID+"/execs/ex-run/logs":
			var off int64
			_, _ = fmt.Sscan(r.URL.Query().Get("offset"), &off)
			var data []byte
			if off == 0 {
				data = logChunk
			}
			next := off + int64(len(data))
			sum := sha256.Sum256(data)
			w.Header().Set("X-AP-Stream", "stdout")
			w.Header().Set("X-AP-Offset", fmt.Sprintf("%d", off))
			w.Header().Set("X-AP-Next-Offset", fmt.Sprintf("%d", next))
			w.Header().Set("X-AP-Total-Bytes", fmt.Sprintf("%d", len(logChunk)))
			w.Header().Set("X-AP-Emitted-Bytes", fmt.Sprintf("%d", len(logChunk)))
			w.Header().Set("X-AP-Truncated", "false")
			w.Header().Set("X-AP-EOF", "false") // Still running!
			w.Header().Set("X-AP-Slice-SHA256", hex.EncodeToString(sum[:]))
			w.Header().Set("X-AP-Source", "sandbox")
			_, _ = w.Write(data)
		}
	}))
	defer srv.Close()

	env := map[string]string{"AP_BASE_URL": srv.URL, "AP_SANDBOX_TOKEN": "tok-read"}

	// P2-4: Download 504 SANDBOX_OPERATION_UNKNOWN -> retryable read failure, NOT writeFenced, NOT inspect_by_key.
	dlOut := filepath.Join(t.TempDir(), "report.txt")
	code, out, _ := runCLI(t, env, "download", "--sandbox", sbxID, "--remote", "outputs/report.txt", "--out", dlOut)
	if code != ExitIntegrityIO || out["retrySafe"] != true || out["sandboxPreserved"] != true || out["nextAction"] != "retry_read_without_deleting_sandbox" {
		t.Fatalf("unexpected download 504 classification: code=%d out=%v", code, out)
	}
	if out["writeFenced"] == true {
		t.Fatalf("download timeout must NEVER set writeFenced=true: %v", out)
	}

	// P2-3: Running exec logs --out (nextOffset == curOffset && !EOF) saves snapshot cleanly without ErrIntegrity.
	logOut := filepath.Join(t.TempDir(), "running.log")
	code, out, _ = runCLI(t, env, "logs", "--sandbox", sbxID, "--exec", "ex-run", "--out", logOut)
	if code != ExitOK || out["eof"] != false || out["partial"] != true || out["moreAvailable"] != true {
		t.Fatalf("expected clean partial snapshot on running exec logs --out, got code=%d out=%v", code, out)
	}
	got, err := os.ReadFile(logOut)
	if err != nil || string(got) != string(logChunk) {
		t.Fatalf("expected saved log snapshot %q, got %q err=%v", string(logChunk), string(got), err)
	}
}

func TestMalformed202ReceiptEntersUnknownRecoveryAndPreservesProfileContext(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodPost && r.URL.Path == "/v1/sandboxes" {
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"id":"88888888-truncated`)) // Corrupt 202 body!
			return
		}
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"error": map[string]any{"code": "SANDBOX_NOT_FOUND", "message": "not yet visible", "status": 404},
		})
	}))
	defer srv.Close()

	cfgPath := filepath.Join(t.TempDir(), "profiles.json")
	stateDir := t.TempDir()
	runCLI(t, map[string]string{"AP_SANDBOX_CONFIG": cfgPath},
		"profile", "set", "--name", "prod", "--base-url", srv.URL, "--token-env", "PROD_TOK")

	code, out, _ := runCLI(t, map[string]string{
		"AP_SANDBOX_CONFIG":    cfgPath,
		"AP_SANDBOX_STATE_DIR": stateDir,
		"PROD_TOK":             "tok-prod",
	}, "create", "--profile", "prod", "--template", "linux-dev", "--network", "none", "--key", "cr_corrupt_202")

	if code != ExitUnknown || out["category"] != "unknown" || out["errorCode"] != "AMBIGUOUS_RESPONSE_UNKNOWN" || out["retrySafe"] != false {
		t.Fatalf("expected ExitUnknown AMBIGUOUS_RESPONSE_UNKNOWN on corrupt 202 body, got code=%d out=%v", code, out)
	}
	nextCmd := fmt.Sprintf("%v", out["nextCommand"])
	if !strings.Contains(nextCmd, "--profile prod") || !strings.Contains(nextCmd, "--create-key cr_corrupt_202") {
		t.Fatalf("expected nextCommand to preserve --profile prod and createKey, got %v", out["nextCommand"])
	}

	// Verify journal recorded lastStatus=unknown (NOT failed).
	code, jOut, _ := runCLI(t, map[string]string{
		"AP_SANDBOX_CONFIG":    cfgPath,
		"AP_SANDBOX_STATE_DIR": stateDir,
		"PROD_TOK":             "tok-prod",
	}, "recover", "--profile", "prod", "--list")
	if code != ExitOK || jOut["count"].(float64) != 1 {
		t.Fatalf("expected 1 journal record, got code=%d out=%v", code, jOut)
	}
	rec := jOut["records"].([]any)[0].(map[string]any)
	if rec["lastStatus"] != "unknown" {
		t.Fatalf("expected journal lastStatus=unknown on corrupt 202, got %v", rec)
	}
}

func TestVersionSubcommandAndFlags(t *testing.T) {
	for _, arg := range []string{"version", "--version", "-v"} {
		code, out, _ := runCLI(t, map[string]string{}, arg)
		if code != ExitOK || out["ok"] != true || out["op"] != "version" {
			t.Fatalf("apsbx %s failed: code=%d out=%v", arg, code, out)
		}
	}
}
