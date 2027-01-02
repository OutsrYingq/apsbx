package apclient

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
)

func TestClientBlocksRedirectsAndProtectsBearerToken(t *testing.T) {
	evilHit := false
	evil := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		evilHit = true
		w.WriteHeader(http.StatusOK)
	}))
	defer evil.Close()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, evil.URL+"/steal", http.StatusFound)
	}))
	defer srv.Close()

	c, err := New(Config{BaseURL: srv.URL, Token: "sbx_secret_token_do_not_leak"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	_, err = c.Capabilities(context.Background())
	if !errors.Is(err, ErrRedirectBlocked) {
		t.Fatalf("expected ErrRedirectBlocked, got %v", err)
	}
	if evilHit {
		t.Fatal("redirect target was contacted; credential leak risk!")
	}
}

func TestClientSelfHostedTLSWithCAFile(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"contractVersion":"v1","callerId":"demo","modelCapabilityEnabled":false,"allowedNetworks":["none"]}`))
	}))
	defer srv.Close()

	// Without CA file, default TLS verification must fail on self-signed cert.
	cNoCA, err := New(Config{BaseURL: srv.URL, Token: "tok"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cNoCA.Capabilities(context.Background()); err == nil {
		t.Fatal("expected TLS failure without CA file")
	}

	// Write server cert as PEM CA file and verify connection succeeds.
	caPath := filepath.Join(t.TempDir(), "ca.pem")
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	if err := os.WriteFile(caPath, pemBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	cWithCA, err := New(Config{BaseURL: srv.URL, Token: "tok", CAFile: caPath})
	if err != nil {
		t.Fatal(err)
	}
	caps, err := cWithCA.Capabilities(context.Background())
	if err != nil {
		t.Fatalf("expected TLS success with CA file, got %v", err)
	}
	if caps.CallerID != "demo" {
		t.Fatalf("unexpected callerId %q", caps.CallerID)
	}
}

func TestDownloadFileIntegrityAndEmptyFile(t *testing.T) {
	mode := "ok"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch mode {
		case "empty":
			sum := sha256.Sum256(nil)
			w.Header().Set("Content-Length", "0")
			w.Header().Set("X-AP-Content-SHA256", hex.EncodeToString(sum[:]))
			w.Header().Set("X-AP-Source", "sandbox")
			w.WriteHeader(http.StatusOK)
		case "bad_sha":
			body := []byte("hello")
			w.Header().Set("Content-Length", "5")
			w.Header().Set("X-AP-Content-SHA256", "0000000000000000000000000000000000000000000000000000000000000000")
			w.Header().Set("X-AP-Source", "sandbox")
			_, _ = w.Write(body)
		case "truncated":
			body := []byte("hello world")
			sum := sha256.Sum256(body)
			w.Header().Set("Content-Length", fmt.Sprintf("%d", len(body)))
			w.Header().Set("X-AP-Content-SHA256", hex.EncodeToString(sum[:]))
			w.Header().Set("X-AP-Source", "sandbox")
			_, _ = w.Write(body[:4]) // truncated before Content-Length
		default:
			body := []byte("verified-content\n")
			sum := sha256.Sum256(body)
			w.Header().Set("Content-Length", fmt.Sprintf("%d", len(body)))
			w.Header().Set("X-AP-Content-SHA256", hex.EncodeToString(sum[:]))
			w.Header().Set("X-AP-Source", "sandbox")
			_, _ = w.Write(body)
		}
	}))
	defer srv.Close()

	c, err := New(Config{BaseURL: srv.URL, Token: "tok"})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()

	// Normal file
	outOK := filepath.Join(dir, "ok.txt")
	res, err := c.DownloadFile(context.Background(), "sbx-1", "outputs/ok.txt", outOK, false, MaxSingleFileBytes)
	if err != nil {
		t.Fatalf("DownloadFile ok: %v", err)
	}
	if res.Bytes != 17 || res.Source != "sandbox" {
		t.Fatalf("unexpected result: %+v", res)
	}

	// Empty 0-byte file with valid empty SHA-256
	mode = "empty"
	outEmpty := filepath.Join(dir, "empty.txt")
	res, err = c.DownloadFile(context.Background(), "sbx-1", "outputs/empty.txt", outEmpty, false, MaxSingleFileBytes)
	if err != nil || res.Bytes != 0 {
		t.Fatalf("expected 0-byte download success, res=%+v err=%v", res, err)
	}

	// Bad SHA must fail and not create destination file
	mode = "bad_sha"
	outBad := filepath.Join(dir, "bad.txt")
	_, err = c.DownloadFile(context.Background(), "sbx-1", "outputs/bad.txt", outBad, false, MaxSingleFileBytes)
	if !errors.Is(err, ErrIntegrity) {
		t.Fatalf("expected ErrIntegrity on bad sha, got %v", err)
	}
	if _, statErr := os.Stat(outBad); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatal("destination file must not exist after failed SHA check")
	}

	// Truncated stream must fail with ErrIntegrity
	mode = "truncated"
	outTrunc := filepath.Join(dir, "trunc.txt")
	_, err = c.DownloadFile(context.Background(), "sbx-1", "outputs/trunc.txt", outTrunc, false, MaxSingleFileBytes)
	if !errors.Is(err, ErrIntegrity) {
		t.Fatalf("expected ErrIntegrity on truncated download, got %v", err)
	}
}

func TestExportRejectsMissingClosingBoundaryAndTamperedManifest(t *testing.T) {
	boundary := "apboundary123"
	archiveBytes := []byte("fake-gzip-bytes")
	sum := sha256.Sum256(archiveBytes)
	manifest := SandboxExportManifest{
		ManifestVersion:   "v1",
		Complete:          true,
		Source:            "sandbox",
		SandboxID:         "sbx-1",
		PodUID:            "pod-uid-1",
		ArchiveSHA256:     hex.EncodeToString(sum[:]),
		ArchiveBytes:      int64(len(archiveBytes)),
		UncompressedBytes: 0,
		EntryCount:        0,
		Entries:           []SandboxExportManifestEntry{},
	}

	buildBody := func(m SandboxExportManifest, includeClose bool) []byte {
		mRaw, _ := json.Marshal(m)
		var buf bytes.Buffer
		fmt.Fprintf(&buf, "--%s\r\n", boundary)
		buf.WriteString("Content-Type: application/gzip\r\n")
		buf.WriteString("Content-Disposition: attachment; name=\"archive\"; filename=\"export.tar.gz\"\r\n\r\n")
		buf.Write(archiveBytes)
		fmt.Fprintf(&buf, "\r\n--%s\r\n", boundary)
		buf.WriteString("Content-Type: application/json\r\n")
		buf.WriteString("Content-Disposition: attachment; name=\"manifest\"; filename=\"manifest.json\"\r\n\r\n")
		buf.Write(mRaw)
		if includeClose {
			fmt.Fprintf(&buf, "\r\n--%s--\r\n", boundary)
		}
		return buf.Bytes()
	}

	caseMode := "ok"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "multipart/mixed; boundary="+boundary)
		w.Header().Set("X-AP-Export-Format", "multipart-tar-gzip-v1")
		w.Header().Set("X-AP-Source", "sandbox")
		w.Header().Set("Cache-Control", "no-store")
		switch caseMode {
		case "no_close":
			_, _ = w.Write(buildBody(manifest, false))
		case "incomplete":
			m := manifest
			m.Complete = false
			_, _ = w.Write(buildBody(m, true))
		case "wrong_pod":
			m := manifest
			m.PodUID = "other-pod"
			_, _ = w.Write(buildBody(m, true))
		default:
			_, _ = w.Write(buildBody(manifest, true))
		}
	}))
	defer srv.Close()

	c, err := New(Config{BaseURL: srv.URL, Token: "tok"})
	if err != nil {
		t.Fatal(err)
	}
	tmpDir := t.TempDir()

	// Valid export
	res, err := c.Export(context.Background(), "sbx-1", "pod-uid-1", SandboxExportRequest{Paths: []string{"outputs"}}, tmpDir, MaxExportArchiveBytes)
	if err != nil {
		t.Fatalf("valid export failed: %v", err)
	}
	_ = os.Remove(res.ArchivePath)

	for _, tc := range []string{"no_close", "incomplete", "wrong_pod"} {
		caseMode = tc
		_, err := c.Export(context.Background(), "sbx-1", "pod-uid-1", SandboxExportRequest{Paths: []string{"outputs"}}, tmpDir, MaxExportArchiveBytes)
		if !errors.Is(err, ErrIntegrity) {
			t.Fatalf("case %s: expected ErrIntegrity, got %v", tc, err)
		}
	}
}

func TestGetExecLogsVerifiesSliceSHA256(t *testing.T) {
	tamper := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data := []byte("hello log\n")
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
		if tamper {
			_, _ = w.Write([]byte("tampered!\n"))
			return
		}
		_, _ = w.Write(data)
	}))
	defer srv.Close()

	c, err := New(Config{BaseURL: srv.URL, Token: "tok"})
	if err != nil {
		t.Fatal(err)
	}
	sl, err := c.GetExecLogs(context.Background(), "sbx-1", "ex-1", "stdout", 0, 1024)
	if err != nil || string(sl.Data) != "hello log\n" || !sl.EOF {
		t.Fatalf("unexpected log slice: %+v err=%v", sl, err)
	}

	tamper = true
	_, err = c.GetExecLogs(context.Background(), "sbx-1", "ex-1", "stdout", 0, 1024)
	if !errors.Is(err, ErrIntegrity) {
		t.Fatalf("expected ErrIntegrity on tampered log slice, got %v", err)
	}
}

func TestMutatingRequestDisablesTransportAutoReplayGetBody(t *testing.T) {
	c, err := New(Config{BaseURL: "https://ap.example.internal", Token: "tok"})
	if err != nil {
		t.Fatal(err)
	}
	req, err := c.newRequest(context.Background(), http.MethodPost, "/v1/sandboxes", bytes.NewReader([]byte(`{"template":"linux-dev"}`)))
	if err != nil {
		t.Fatal(err)
	}
	if req.GetBody != nil {
		t.Fatalf("POST request must have nil GetBody to prevent silent HTTP transport replay")
	}
	delReq, err := c.newRequest(context.Background(), http.MethodDelete, "/v1/sandboxes/sbx-1", bytes.NewReader([]byte(`{}`)))
	if err != nil {
		t.Fatal(err)
	}
	if delReq.GetBody != nil {
		t.Fatalf("DELETE request must have nil GetBody")
	}
}

func TestGetExecLogsRejectsInvalidOffsetAndTotalInvariants(t *testing.T) {
	cases := []struct {
		name         string
		reqOffset    int64
		respOffset   string
		respNext     string
		respTotal    string
		respEmitted  string
		respEOF      string
		body         string
	}{
		{"offset_mismatch", 5, "0", "4", "10", "10", "false", "abcd"},
		{"next_exceeds_total", 0, "0", "4", "3", "3", "false", "abcd"},
		{"eof_before_total", 0, "0", "4", "10", "10", "true", "abcd"},
		{"emitted_less_than_total", 0, "0", "4", "10", "5", "false", "abcd"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				sum := sha256.Sum256([]byte(tc.body))
				w.Header().Set("X-AP-Stream", "stdout")
				w.Header().Set("X-AP-Offset", tc.respOffset)
				w.Header().Set("X-AP-Next-Offset", tc.respNext)
				w.Header().Set("X-AP-Total-Bytes", tc.respTotal)
				w.Header().Set("X-AP-Emitted-Bytes", tc.respEmitted)
				w.Header().Set("X-AP-Truncated", "false")
				w.Header().Set("X-AP-EOF", tc.respEOF)
				w.Header().Set("X-AP-Slice-SHA256", hex.EncodeToString(sum[:]))
				w.Header().Set("X-AP-Source", "sandbox")
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()

			c, err := New(Config{BaseURL: srv.URL, Token: "tok"})
			if err != nil {
				t.Fatal(err)
			}
			_, err = c.GetExecLogs(context.Background(), "sbx-1", "ex-1", "stdout", tc.reqOffset, 1024)
			if !errors.Is(err, ErrIntegrity) {
				t.Fatalf("case %s: expected ErrIntegrity, got %v", tc.name, err)
			}
		})
	}
}

func TestCommitTempFileConcurrentAtomicNoOverwrite(t *testing.T) {
	dir := t.TempDir()
	dst := filepath.Join(dir, "report.md")

	const workers = 16
	var (
		wg        sync.WaitGroup
		succeeded atomic.Int32
		conflicts atomic.Int32
		otherErr  atomic.Int32
	)
	start := make(chan struct{})

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			tmp, err := os.CreateTemp(dir, ".race-*.tmp")
			if err != nil {
				otherErr.Add(1)
				return
			}
			tmpPath := tmp.Name()
			defer os.Remove(tmpPath)
			payload := fmt.Sprintf("worker-%02d-payload\n", id)
			_, _ = tmp.WriteString(payload)
			_ = tmp.Sync()
			_ = tmp.Close()

			<-start
			err = CommitTempFile(tmpPath, dst, false, 0o644)
			if err == nil {
				succeeded.Add(1)
			} else if errors.Is(err, ErrLocalExists) {
				conflicts.Add(1)
			} else {
				otherErr.Add(1)
				t.Errorf("worker %d unexpected err: %v", id, err)
			}
		}(i)
	}

	close(start)
	wg.Wait()

	if succeeded.Load() != 1 || conflicts.Load() != workers-1 || otherErr.Load() != 0 {
		t.Fatalf("expected exactly 1 success and %d ErrLocalExists conflicts, got ok=%d conflicts=%d other=%d",
			workers-1, succeeded.Load(), conflicts.Load(), otherErr.Load())
	}
	raw, err := os.ReadFile(dst)
	if err != nil || len(raw) == 0 {
		t.Fatalf("expected intact committed file, got len=%d err=%v", len(raw), err)
	}
}
