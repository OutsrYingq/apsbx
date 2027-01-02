package apclient

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	DefaultHTTPTimeout       = 45 * time.Second
	DefaultStreamTimeout     = 330 * time.Second
	MaxSingleFileBytes int64 = 128 * 1024 * 1024
	MaxLogSliceBytes   int64 = 4 * 1024 * 1024
	MaxErrorBodyBytes  int64 = 64 * 1024
	MaxJSONBodyBytes   int64 = 16 * 1024 * 1024
)

// Config controls construction of an AP Sandbox public HTTP client.
type Config struct {
	BaseURL       string
	Token         string
	CAFile        string
	HTTPTimeout   time.Duration
	StreamTimeout time.Duration
	UserAgent     string
}

// Client talks exclusively to the public AgentPlatform Sandbox HTTP API.
type Client struct {
	baseURL      string
	token        string
	userAgent    string
	httpClient   *http.Client
	streamClient *http.Client
}

// New constructs a hardened HTTP client with strict TLS verification,
// redirect blocking, and raw byte preservation (DisableCompression).
func New(cfg Config) (*Client, error) {
	rawBase := strings.TrimSpace(cfg.BaseURL)
	if rawBase == "" {
		return nil, errors.New("base URL is required")
	}
	parsed, err := url.Parse(rawBase)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return nil, fmt.Errorf("invalid base URL %q: must be http:// or https:// with host", rawBase)
	}
	if parsed.User != nil {
		return nil, errors.New("base URL must not embed userinfo credentials")
	}
	token := strings.TrimSpace(cfg.Token)
	if token == "" {
		return nil, errors.New("sandbox caller token is required")
	}
	if strings.ContainsAny(token, "\r\n") {
		return nil, errors.New("sandbox caller token contains invalid control characters")
	}

	tlsCfg := &tls.Config{
		MinVersion: tls.VersionTLS12,
	}
	if caFile := strings.TrimSpace(cfg.CAFile); caFile != "" {
		pemBytes, err := os.ReadFile(caFile)
		if err != nil {
			return nil, fmt.Errorf("read CA file: %w", err)
		}
		pool, err := x509.SystemCertPool()
		if err != nil || pool == nil {
			pool = x509.NewCertPool()
		}
		if !pool.AppendCertsFromPEM(pemBytes) {
			return nil, fmt.Errorf("CA file %q contains no valid PEM certificates", caFile)
		}
		tlsCfg.RootCAs = pool
	}

	httpTimeout := cfg.HTTPTimeout
	if httpTimeout <= 0 {
		httpTimeout = DefaultHTTPTimeout
	}
	streamTimeout := cfg.StreamTimeout
	if streamTimeout <= 0 {
		streamTimeout = DefaultStreamTimeout
	}

	makeTransport := func(respHeaderTimeout time.Duration) *http.Transport {
		return &http.Transport{
			Proxy: http.ProxyFromEnvironment,
			DialContext: (&net.Dialer{
				Timeout:   15 * time.Second,
				KeepAlive: 30 * time.Second,
			}).DialContext,
			TLSClientConfig:       tlsCfg,
			TLSHandshakeTimeout:   15 * time.Second,
			ResponseHeaderTimeout: respHeaderTimeout,
			IdleConnTimeout:       60 * time.Second,
			// DisableCompression prevents net/http from requesting gzip and transparently
			// mutating response streams, which would invalidate SHA-256 and Content-Length checks.
			DisableCompression: true,
		}
	}

	rejectRedirects := func(*http.Request, []*http.Request) error {
		return ErrRedirectBlocked
	}

	ua := strings.TrimSpace(cfg.UserAgent)
	if ua == "" {
		ua = "apsbx/0.1"
	}

	return &Client{
		baseURL:   strings.TrimRight(rawBase, "/"),
		token:     token,
		userAgent: ua,
		httpClient: &http.Client{
			Transport:     makeTransport(40 * time.Second),
			Timeout:       httpTimeout,
			CheckRedirect: rejectRedirects,
		},
		streamClient: &http.Client{
			Transport:     makeTransport(0),
			Timeout:       streamTimeout,
			CheckRedirect: rejectRedirects,
		},
	}, nil
}

func (c *Client) BaseURL() string {
	return c.baseURL
}

func (c *Client) newRequest(ctx context.Context, method, path string, body io.Reader) (*http.Request, error) {
	// Wrap non-nil mutating bodies in io.NopCloser so Go's http.NewRequest does NOT
	// auto-populate req.GetBody and silently replay keyed writes on keep-alive errors.
	if body != nil && method != http.MethodGet && method != http.MethodHead {
		body = io.NopCloser(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("User-Agent", c.userAgent)
	return req, nil
}

func (c *Client) doJSON(ctx context.Context, method, path string, headers map[string]string, reqBody any, expectedStatuses []int, out any) (int, error) {
	var bodyReader io.Reader
	if reqBody != nil {
		raw, err := json.Marshal(reqBody)
		if err != nil {
			return 0, fmt.Errorf("marshal request: %w", err)
		}
		bodyReader = bytes.NewReader(raw)
	}
	req, err := c.newRequest(ctx, method, path, bodyReader)
	if err != nil {
		return 0, err
	}
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()

	if !containsStatus(expectedStatuses, resp.StatusCode) {
		return resp.StatusCode, decodeAPIError(resp)
	}
	if out == nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, MaxErrorBodyBytes))
		return resp.StatusCode, nil
	}
	data, err := readBounded(resp.Body, MaxJSONBodyBytes)
	if err != nil {
		return resp.StatusCode, fmt.Errorf("%w: read response body: %v", ErrAmbiguousResponse, err)
	}
	if err := json.Unmarshal(data, out); err != nil {
		return resp.StatusCode, fmt.Errorf("%w: decode response json: %v", ErrAmbiguousResponse, err)
	}
	return resp.StatusCode, nil
}

func decodeAPIError(resp *http.Response) error {
	apiErr := &APIError{
		Status:            resp.StatusCode,
		RetryAfterSeconds: parseRetryAfter(resp.Header.Get("Retry-After")),
	}
	raw, err := readBounded(resp.Body, MaxErrorBodyBytes)
	if err != nil || len(raw) == 0 {
		apiErr.Unstructured = true
		return apiErr
	}
	var env errorEnvelope
	if err := json.Unmarshal(raw, &env); err == nil && env.Error.Code != "" {
		apiErr.Code = env.Error.Code
		apiErr.Message = env.Error.Message
		apiErr.TraceID = env.Error.TraceID
		return apiErr
	}
	apiErr.Unstructured = true
	return apiErr
}

func parseRetryAfter(raw string) int {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	secs, err := strconv.Atoi(raw)
	if err != nil || secs < 0 {
		return 0
	}
	return secs
}

func containsStatus(list []int, status int) bool {
	for _, s := range list {
		if s == status {
			return true
		}
	}
	return false
}

func readBounded(r io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%w: response exceeded %d byte bound", ErrIntegrity, limit)
	}
	return data, nil
}

// ValidatePathSegment ensures path parameters are non-empty and never "." or "..".
func ValidatePathSegment(name, value string) error {
	if value == "" || value == "." || value == ".." || strings.ContainsAny(value, "/\\\x00") {
		return fmt.Errorf("invalid %s %q", name, value)
	}
	return nil
}

// 1. Capabilities & Templates

func (c *Client) Capabilities(ctx context.Context) (SandboxCapabilities, error) {
	var out SandboxCapabilities
	_, err := c.doJSON(ctx, http.MethodGet, "/v1/sandbox/capabilities", nil, nil, []int{http.StatusOK}, &out)
	return out, err
}

func (c *Client) ListTemplates(ctx context.Context) (SandboxTemplateList, error) {
	var out SandboxTemplateList
	_, err := c.doJSON(ctx, http.MethodGet, "/v1/sandbox/templates", nil, nil, []int{http.StatusOK}, &out)
	return out, err
}

func (c *Client) GetTemplate(ctx context.Context, name string) (SandboxTemplate, error) {
	var out SandboxTemplate
	if err := ValidatePathSegment("template", name); err != nil {
		return out, err
	}
	_, err := c.doJSON(ctx, http.MethodGet, "/v1/sandbox/templates/"+url.PathEscape(name), nil, nil, []int{http.StatusOK}, &out)
	return out, err
}

// 2. Sandbox Lifecycle

func (c *Client) CreateSandbox(ctx context.Context, createKey string, req SandboxCreateRequest) (SandboxView, int, error) {
	var out SandboxView
	if err := ValidatePathSegment("createKey", createKey); err != nil {
		return out, 0, err
	}
	status, err := c.doJSON(ctx, http.MethodPost, "/v1/sandboxes", map[string]string{
		"Idempotency-Key": createKey,
	}, req, []int{http.StatusOK, http.StatusAccepted}, &out)
	if err == nil && strings.TrimSpace(out.ID) == "" {
		return out, status, fmt.Errorf("%w: sandbox create receipt missing id", ErrAmbiguousResponse)
	}
	return out, status, err
}

func (c *Client) GetSandboxByCreateKey(ctx context.Context, createKey string) (SandboxCreateKeyLookup, error) {
	var out SandboxCreateKeyLookup
	if err := ValidatePathSegment("createKey", createKey); err != nil {
		return out, err
	}
	_, err := c.doJSON(ctx, http.MethodGet, "/v1/sandbox/create-keys/"+url.PathEscape(createKey), nil, nil, []int{http.StatusOK}, &out)
	return out, err
}

func (c *Client) ListSandboxes(ctx context.Context, params ListSandboxesParams) (SandboxList, error) {
	var out SandboxList
	q := url.Values{}
	if params.State != "" {
		q.Set("state", params.State)
	}
	for _, lbl := range params.Labels {
		q.Add("label", lbl)
	}
	if params.Limit > 0 {
		q.Set("limit", strconv.Itoa(params.Limit))
	}
	if params.Cursor != "" {
		q.Set("cursor", params.Cursor)
	}
	path := "/v1/sandboxes"
	if encoded := q.Encode(); encoded != "" {
		path += "?" + encoded
	}
	_, err := c.doJSON(ctx, http.MethodGet, path, nil, nil, []int{http.StatusOK}, &out)
	return out, err
}

func (c *Client) GetSandbox(ctx context.Context, sandboxID string) (SandboxView, error) {
	var out SandboxView
	if err := ValidatePathSegment("sandboxId", sandboxID); err != nil {
		return out, err
	}
	_, err := c.doJSON(ctx, http.MethodGet, "/v1/sandboxes/"+url.PathEscape(sandboxID), nil, nil, []int{http.StatusOK}, &out)
	return out, err
}

func (c *Client) DeleteSandbox(ctx context.Context, sandboxID string) (SandboxView, int, error) {
	var out SandboxView
	if err := ValidatePathSegment("sandboxId", sandboxID); err != nil {
		return out, 0, err
	}
	status, err := c.doJSON(ctx, http.MethodDelete, "/v1/sandboxes/"+url.PathEscape(sandboxID), nil, nil, []int{http.StatusOK, http.StatusAccepted}, &out)
	return out, status, err
}

// 3. Uploads & Single-File Download

func (c *Client) Upload(ctx context.Context, sandboxID, uploadKey, mode, target, contentSHA256 string, contentLength int64, body io.Reader) (SandboxUploadReceipt, int, error) {
	var out SandboxUploadReceipt
	if err := ValidatePathSegment("sandboxId", sandboxID); err != nil {
		return out, 0, err
	}
	if err := ValidatePathSegment("uploadKey", uploadKey); err != nil {
		return out, 0, err
	}
	var contentType string
	switch mode {
	case "directory":
		contentType = "application/gzip"
	case "file":
		contentType = "application/octet-stream"
	default:
		return out, 0, fmt.Errorf("invalid upload mode %q", mode)
	}

	req, err := c.newRequest(ctx, http.MethodPost, "/v1/sandboxes/"+url.PathEscape(sandboxID)+"/uploads", body)
	if err != nil {
		return out, 0, err
	}
	req.ContentLength = contentLength
	req.Header.Set("Idempotency-Key", uploadKey)
	req.Header.Set("X-AP-Upload-Mode", mode)
	req.Header.Set("X-AP-Upload-Target", target)
	req.Header.Set("X-AP-Content-SHA256", contentSHA256)
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Accept", "application/json")

	resp, err := c.streamClient.Do(req)
	if err != nil {
		return out, 0, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		return out, resp.StatusCode, decodeAPIError(resp)
	}
	data, err := readBounded(resp.Body, MaxJSONBodyBytes)
	if err != nil {
		return out, resp.StatusCode, fmt.Errorf("%w: read upload receipt: %v", ErrAmbiguousResponse, err)
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return out, resp.StatusCode, fmt.Errorf("%w: decode upload receipt: %v", ErrAmbiguousResponse, err)
	}
	if strings.TrimSpace(out.Status) == "" {
		return out, resp.StatusCode, fmt.Errorf("%w: upload receipt missing status", ErrAmbiguousResponse)
	}
	return out, resp.StatusCode, nil
}

func (c *Client) GetUploadByKey(ctx context.Context, sandboxID, uploadKey string) (SandboxUploadReceipt, error) {
	var out SandboxUploadReceipt
	if err := ValidatePathSegment("sandboxId", sandboxID); err != nil {
		return out, err
	}
	if err := ValidatePathSegment("uploadKey", uploadKey); err != nil {
		return out, err
	}
	path := "/v1/sandboxes/" + url.PathEscape(sandboxID) + "/upload-keys/" + url.PathEscape(uploadKey)
	_, err := c.doJSON(ctx, http.MethodGet, path, nil, nil, []int{http.StatusOK}, &out)
	return out, err
}

// DownloadFile streams GET /v1/sandboxes/{id}/files?path=<remotePath> to a same-directory
// temp file, verifies Content-Length, X-AP-Content-SHA256, and X-AP-Source == "sandbox"
// (including 0-byte files), and atomically commits to outPath.
func (c *Client) DownloadFile(ctx context.Context, sandboxID, remotePath, outPath string, overwrite bool, maxBytes int64) (DownloadFileResult, error) {
	var res DownloadFileResult
	if err := ValidatePathSegment("sandboxId", sandboxID); err != nil {
		return res, err
	}
	if strings.TrimSpace(remotePath) == "" {
		return res, errors.New("remote path is required")
	}
	if strings.TrimSpace(outPath) == "" {
		return res, errors.New("output path is required")
	}
	if maxBytes <= 0 || maxBytes > MaxSingleFileBytes {
		maxBytes = MaxSingleFileBytes
	}

	if !overwrite {
		if _, err := os.Lstat(outPath); err == nil {
			return res, fmt.Errorf("%w: %s (pass --overwrite to replace)", ErrLocalExists, outPath)
		} else if !errors.Is(err, os.ErrNotExist) {
			return res, fmt.Errorf("stat destination: %w", err)
		}
	}

	q := url.Values{}
	q.Set("path", remotePath)
	reqPath := "/v1/sandboxes/" + url.PathEscape(sandboxID) + "/files?" + q.Encode()
	req, err := c.newRequest(ctx, http.MethodGet, reqPath, nil)
	if err != nil {
		return res, err
	}

	resp, err := c.streamClient.Do(req)
	if err != nil {
		return res, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return res, decodeAPIError(resp)
	}

	expectedLen, err := parseHeaderInt64(resp.Header, "Content-Length")
	if err != nil {
		return res, fmt.Errorf("%w: %v", ErrIntegrity, err)
	}
	if expectedLen < 0 || expectedLen > maxBytes {
		return res, fmt.Errorf("%w: Content-Length %d out of bounds [0, %d]", ErrIntegrity, expectedLen, maxBytes)
	}
	expectedSHA := strings.TrimSpace(resp.Header.Get("X-AP-Content-SHA256"))
	if !isHexSHA256(expectedSHA) {
		return res, fmt.Errorf("%w: missing or invalid X-AP-Content-SHA256 header", ErrIntegrity)
	}
	source := strings.TrimSpace(resp.Header.Get("X-AP-Source"))
	if source != "sandbox" {
		return res, fmt.Errorf("%w: unexpected X-AP-Source %q", ErrIntegrity, source)
	}

	dstDir := filepath.Dir(outPath)
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		return res, fmt.Errorf("create output directory: %w", err)
	}
	tmpFile, err := os.CreateTemp(dstDir, ".apsbx-dl-*")
	if err != nil {
		return res, fmt.Errorf("create temp file: %w", err)
	}
	tmpPath := tmpFile.Name()
	cleanupTmp := true
	defer func() {
		_ = tmpFile.Close()
		if cleanupTmp {
			_ = os.Remove(tmpPath)
		}
	}()

	hasher := sha256.New()
	written, err := io.Copy(io.MultiWriter(tmpFile, hasher), io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return res, fmt.Errorf("%w: stream file body: %v", ErrIntegrity, err)
	}
	if written > maxBytes {
		return res, fmt.Errorf("%w: response exceeded %d byte limit", ErrIntegrity, maxBytes)
	}
	if written != expectedLen {
		return res, fmt.Errorf("%w: truncated or mismatched length: got %d bytes, expected Content-Length %d", ErrIntegrity, written, expectedLen)
	}
	actualSHA := hex.EncodeToString(hasher.Sum(nil))
	if actualSHA != expectedSHA {
		return res, fmt.Errorf("%w: sha256 mismatch: got %s, expected %s", ErrIntegrity, actualSHA, expectedSHA)
	}
	if err := tmpFile.Sync(); err != nil {
		return res, fmt.Errorf("sync temp file: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		return res, fmt.Errorf("close temp file: %w", err)
	}

	if err := CommitTempFile(tmpPath, outPath, overwrite, 0o644); err != nil {
		return res, err
	}
	cleanupTmp = false

	res = DownloadFileResult{
		Path:   outPath,
		Bytes:  written,
		SHA256: actualSHA,
		Source: source,
	}
	return res, nil
}

// 4. Execs & Logs

func (c *Client) CreateExec(ctx context.Context, sandboxID, opKey string, req SandboxExecRequest) (SandboxExecView, int, error) {
	var out SandboxExecView
	if err := ValidatePathSegment("sandboxId", sandboxID); err != nil {
		return out, 0, err
	}
	if err := ValidatePathSegment("opKey", opKey); err != nil {
		return out, 0, err
	}
	path := "/v1/sandboxes/" + url.PathEscape(sandboxID) + "/execs"
	status, err := c.doJSON(ctx, http.MethodPost, path, map[string]string{
		"Idempotency-Key": opKey,
	}, req, []int{http.StatusOK, http.StatusAccepted}, &out)
	if err == nil && strings.TrimSpace(out.ExecID) == "" {
		return out, status, fmt.Errorf("%w: exec receipt missing execId", ErrAmbiguousResponse)
	}
	return out, status, err
}

func (c *Client) ListExecs(ctx context.Context, sandboxID string, limit int, cursor string) (SandboxExecList, error) {
	var out SandboxExecList
	if err := ValidatePathSegment("sandboxId", sandboxID); err != nil {
		return out, err
	}
	q := url.Values{}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	if cursor != "" {
		q.Set("cursor", cursor)
	}
	path := "/v1/sandboxes/" + url.PathEscape(sandboxID) + "/execs"
	if enc := q.Encode(); enc != "" {
		path += "?" + enc
	}
	_, err := c.doJSON(ctx, http.MethodGet, path, nil, nil, []int{http.StatusOK}, &out)
	return out, err
}

func (c *Client) GetExec(ctx context.Context, sandboxID, execID string, waitMs int) (SandboxExecView, error) {
	var out SandboxExecView
	if err := ValidatePathSegment("sandboxId", sandboxID); err != nil {
		return out, err
	}
	if err := ValidatePathSegment("execId", execID); err != nil {
		return out, err
	}
	path := "/v1/sandboxes/" + url.PathEscape(sandboxID) + "/execs/" + url.PathEscape(execID)
	if waitMs > 0 {
		path += "?waitMs=" + strconv.Itoa(waitMs)
	}
	_, err := c.doJSON(ctx, http.MethodGet, path, nil, nil, []int{http.StatusOK}, &out)
	return out, err
}

func (c *Client) GetExecByKey(ctx context.Context, sandboxID, opKey string) (SandboxExecView, error) {
	var out SandboxExecView
	if err := ValidatePathSegment("sandboxId", sandboxID); err != nil {
		return out, err
	}
	if err := ValidatePathSegment("opKey", opKey); err != nil {
		return out, err
	}
	path := "/v1/sandboxes/" + url.PathEscape(sandboxID) + "/exec-keys/" + url.PathEscape(opKey)
	_, err := c.doJSON(ctx, http.MethodGet, path, nil, nil, []int{http.StatusOK}, &out)
	return out, err
}

func (c *Client) KillExec(ctx context.Context, sandboxID, execID string, gracePeriodSeconds *int) (SandboxExecView, int, error) {
	var out SandboxExecView
	if err := ValidatePathSegment("sandboxId", sandboxID); err != nil {
		return out, 0, err
	}
	if err := ValidatePathSegment("execId", execID); err != nil {
		return out, 0, err
	}
	var reqBody any
	if gracePeriodSeconds != nil {
		reqBody = SandboxExecKillRequest{GracePeriodSeconds: gracePeriodSeconds}
	}
	path := "/v1/sandboxes/" + url.PathEscape(sandboxID) + "/execs/" + url.PathEscape(execID) + "/kill"
	status, err := c.doJSON(ctx, http.MethodPost, path, nil, reqBody, []int{http.StatusOK, http.StatusAccepted}, &out)
	return out, status, err
}

func (c *Client) GetExecLogs(ctx context.Context, sandboxID, execID, stream string, offset, maxBytes int64) (LogSlice, error) {
	var slice LogSlice
	if err := ValidatePathSegment("sandboxId", sandboxID); err != nil {
		return slice, err
	}
	if err := ValidatePathSegment("execId", execID); err != nil {
		return slice, err
	}
	if stream != "stdout" && stream != "stderr" {
		return slice, fmt.Errorf("invalid stream %q: must be stdout or stderr", stream)
	}
	q := url.Values{}
	q.Set("stream", stream)
	if offset > 0 {
		q.Set("offset", strconv.FormatInt(offset, 10))
	}
	if maxBytes > 0 {
		if maxBytes > MaxLogSliceBytes {
			maxBytes = MaxLogSliceBytes
		}
		q.Set("maxBytes", strconv.FormatInt(maxBytes, 10))
	}

	reqPath := "/v1/sandboxes/" + url.PathEscape(sandboxID) + "/execs/" + url.PathEscape(execID) + "/logs?" + q.Encode()
	req, err := c.newRequest(ctx, http.MethodGet, reqPath, nil)
	if err != nil {
		return slice, err
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return slice, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return slice, decodeAPIError(resp)
	}

	gotStream := strings.TrimSpace(resp.Header.Get("X-AP-Stream"))
	if gotStream != stream {
		return slice, fmt.Errorf("%w: X-AP-Stream %q != requested %q", ErrIntegrity, gotStream, stream)
	}
	gotOffset, err := parseHeaderInt64(resp.Header, "X-AP-Offset")
	if err != nil {
		return slice, fmt.Errorf("%w: %v", ErrIntegrity, err)
	}
	nextOffset, err := parseHeaderInt64(resp.Header, "X-AP-Next-Offset")
	if err != nil {
		return slice, fmt.Errorf("%w: %v", ErrIntegrity, err)
	}
	totalBytes, err := parseHeaderInt64(resp.Header, "X-AP-Total-Bytes")
	if err != nil {
		return slice, fmt.Errorf("%w: %v", ErrIntegrity, err)
	}
	emittedBytes, err := parseHeaderInt64(resp.Header, "X-AP-Emitted-Bytes")
	if err != nil {
		return slice, fmt.Errorf("%w: %v", ErrIntegrity, err)
	}
	truncated, err := parseHeaderBool(resp.Header, "X-AP-Truncated")
	if err != nil {
		return slice, fmt.Errorf("%w: %v", ErrIntegrity, err)
	}
	eof, err := parseHeaderBool(resp.Header, "X-AP-EOF")
	if err != nil {
		return slice, fmt.Errorf("%w: %v", ErrIntegrity, err)
	}
	expectedSHA := strings.TrimSpace(resp.Header.Get("X-AP-Slice-SHA256"))
	if !isHexSHA256(expectedSHA) {
		return slice, fmt.Errorf("%w: missing or invalid X-AP-Slice-SHA256", ErrIntegrity)
	}
	source := strings.TrimSpace(resp.Header.Get("X-AP-Source"))
	if source != "sandbox" {
		return slice, fmt.Errorf("%w: unexpected X-AP-Source %q", ErrIntegrity, source)
	}

	limit := MaxLogSliceBytes
	if maxBytes > 0 && maxBytes < limit {
		limit = maxBytes
	}
	data, err := readBounded(resp.Body, limit)
	if err != nil {
		return slice, fmt.Errorf("%w: read log slice: %v", ErrIntegrity, err)
	}
	if gotOffset != offset {
		return slice, fmt.Errorf("%w: log slice offset %d != requested %d", ErrIntegrity, gotOffset, offset)
	}
	if gotOffset < 0 || nextOffset < gotOffset || totalBytes < 0 || emittedBytes < 0 {
		return slice, fmt.Errorf("%w: invalid negative or decreasing log slice headers (offset=%d next=%d total=%d emitted=%d)", ErrIntegrity, gotOffset, nextOffset, totalBytes, emittedBytes)
	}
	if nextOffset > totalBytes {
		return slice, fmt.Errorf("%w: log slice nextOffset %d exceeds totalBytes %d", ErrIntegrity, nextOffset, totalBytes)
	}
	if emittedBytes < totalBytes {
		return slice, fmt.Errorf("%w: log slice emittedBytes %d < totalBytes %d", ErrIntegrity, emittedBytes, totalBytes)
	}
	if eof && nextOffset != totalBytes {
		return slice, fmt.Errorf("%w: log slice eof=true but nextOffset %d != totalBytes %d", ErrIntegrity, nextOffset, totalBytes)
	}
	if gotOffset+int64(len(data)) != nextOffset {
		return slice, fmt.Errorf("%w: log slice offset mismatch: %d + %d != %d", ErrIntegrity, gotOffset, len(data), nextOffset)
	}
	sum := sha256.Sum256(data)
	actualSHA := hex.EncodeToString(sum[:])
	if actualSHA != expectedSHA {
		return slice, fmt.Errorf("%w: log slice sha256 mismatch: got %s, expected %s", ErrIntegrity, actualSHA, expectedSHA)
	}

	return LogSlice{
		Stream:       gotStream,
		Offset:       gotOffset,
		NextOffset:   nextOffset,
		TotalBytes:   totalBytes,
		EmittedBytes: emittedBytes,
		Truncated:    truncated,
		EOF:          eof,
		SliceSHA256:  actualSHA,
		Source:       source,
		Data:         data,
	}, nil
}

func parseHeaderInt64(h http.Header, key string) (int64, error) {
	raw := strings.TrimSpace(h.Get(key))
	if raw == "" {
		return 0, fmt.Errorf("missing required header %s", key)
	}
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid integer header %s=%q: %w", key, raw, err)
	}
	return v, nil
}

func parseHeaderBool(h http.Header, key string) (bool, error) {
	raw := strings.TrimSpace(h.Get(key))
	switch raw {
	case "true":
		return true, nil
	case "false":
		return false, nil
	default:
		return false, fmt.Errorf("invalid boolean header %s=%q", key, raw)
	}
}

func isHexSHA256(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}
