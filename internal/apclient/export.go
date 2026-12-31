package apclient

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"strings"
)

const (
	MaxExportArchiveBytes  int64 = 256 * 1024 * 1024
	MaxExportManifestBytes int64 = 16 * 1024 * 1024
)

// tailCaptureReader keeps the last maxTail bytes seen on the stream so we can
// independently verify that the multipart closing delimiter "--<boundary>--" arrived.
type tailCaptureReader struct {
	r       io.Reader
	maxTail int
	tail    []byte
}

func (t *tailCaptureReader) Read(p []byte) (int, error) {
	n, err := t.r.Read(p)
	if n > 0 {
		chunk := p[:n]
		if len(chunk) >= t.maxTail {
			t.tail = append(t.tail[:0], chunk[len(chunk)-t.maxTail:]...)
		} else {
			t.tail = append(t.tail, chunk...)
			if len(t.tail) > t.maxTail {
				t.tail = append(t.tail[:0], t.tail[len(t.tail)-t.maxTail:]...)
			}
		}
	}
	return n, err
}

// Export streams POST /v1/sandboxes/{id}/exports into a verified temporary archive file.
// The caller owns removing res.ArchivePath when done (or committing it atomically).
func (c *Client) Export(ctx context.Context, sandboxID, expectedPodUID string, reqBody SandboxExportRequest, tmpDir string, maxArchiveBytes int64) (ExportDownloadResult, error) {
	var res ExportDownloadResult
	if err := ValidatePathSegment("sandboxId", sandboxID); err != nil {
		return res, err
	}
	if len(reqBody.Paths) == 0 {
		return res, errors.New("at least one export path is required")
	}
	if reqBody.Format == "" {
		reqBody.Format = "tar+gzip"
	}
	if maxArchiveBytes <= 0 || maxArchiveBytes > MaxExportArchiveBytes {
		maxArchiveBytes = MaxExportArchiveBytes
	}

	rawBody, err := json.Marshal(reqBody)
	if err != nil {
		return res, fmt.Errorf("marshal export request: %w", err)
	}
	req, err := c.newRequest(ctx, http.MethodPost, "/v1/sandboxes/"+url.PathEscape(sandboxID)+"/exports", bytes.NewReader(rawBody))
	if err != nil {
		return res, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "multipart/mixed")

	resp, err := c.streamClient.Do(req)
	if err != nil {
		return res, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return res, decodeAPIError(resp)
	}

	if got := strings.TrimSpace(resp.Header.Get("X-AP-Export-Format")); got != "multipart-tar-gzip-v1" {
		return res, fmt.Errorf("%w: unexpected X-AP-Export-Format %q", ErrIntegrity, got)
	}
	if got := strings.TrimSpace(resp.Header.Get("X-AP-Source")); got != "sandbox" {
		return res, fmt.Errorf("%w: unexpected X-AP-Source %q", ErrIntegrity, got)
	}

	mediaType, params, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if err != nil || mediaType != "multipart/mixed" || strings.TrimSpace(params["boundary"]) == "" {
		return res, fmt.Errorf("%w: invalid multipart/mixed Content-Type header", ErrIntegrity)
	}
	boundary := params["boundary"]
	closingMarker := []byte("--" + boundary + "--")

	if tmpDir != "" {
		if err := os.MkdirAll(tmpDir, 0o755); err != nil {
			return res, fmt.Errorf("create export temp dir: %w", err)
		}
	}
	tmpFile, err := os.CreateTemp(tmpDir, ".apsbx-export-*.tar.gz")
	if err != nil {
		return res, fmt.Errorf("create export temp file: %w", err)
	}
	tmpPath := tmpFile.Name()
	cleanupTmp := true
	defer func() {
		_ = tmpFile.Close()
		if cleanupTmp {
			_ = os.Remove(tmpPath)
		}
	}()

	tailReader := &tailCaptureReader{
		r:       resp.Body,
		maxTail: len(closingMarker) + 128,
	}
	br := bufio.NewReaderSize(tailReader, 64*1024)
	mr := multipart.NewReader(br, boundary)

	// Part 1: archive (application/gzip)
	part1, err := mr.NextPart()
	if err != nil {
		return res, fmt.Errorf("%w: read archive part: %v", ErrIntegrity, err)
	}
	if err := checkMultipartPart(part1, "archive", "application/gzip"); err != nil {
		return res, fmt.Errorf("%w: %v", ErrIntegrity, err)
	}
	hasher := sha256.New()
	archiveBytes, err := io.Copy(io.MultiWriter(tmpFile, hasher), io.LimitReader(part1, maxArchiveBytes+1))
	if err != nil {
		return res, fmt.Errorf("%w: stream archive part: %v", ErrIntegrity, err)
	}
	if archiveBytes > maxArchiveBytes {
		return res, fmt.Errorf("%w: export archive exceeded %d byte bound", ErrIntegrity, maxArchiveBytes)
	}
	if err := part1.Close(); err != nil {
		return res, fmt.Errorf("%w: close archive part: %v", ErrIntegrity, err)
	}
	if err := tmpFile.Sync(); err != nil {
		return res, fmt.Errorf("sync export temp file: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		return res, fmt.Errorf("close export temp file: %w", err)
	}

	// Part 2: manifest (application/json)
	part2, err := mr.NextPart()
	if err != nil {
		return res, fmt.Errorf("%w: read manifest part: %v", ErrIntegrity, err)
	}
	if err := checkMultipartPart(part2, "manifest", "application/json"); err != nil {
		return res, fmt.Errorf("%w: %v", ErrIntegrity, err)
	}
	manifestRaw, err := readBounded(part2, MaxExportManifestBytes)
	if err != nil {
		return res, fmt.Errorf("%w: read manifest body: %v", ErrIntegrity, err)
	}
	if err := part2.Close(); err != nil {
		return res, fmt.Errorf("%w: close manifest part: %v", ErrIntegrity, err)
	}

	// Confirm no third part AND genuine closing delimiter "--<boundary>--".
	if _, err := mr.NextPart(); !errors.Is(err, io.EOF) {
		if err == nil {
			return res, fmt.Errorf("%w: unexpected third part after manifest", ErrIntegrity)
		}
		return res, fmt.Errorf("%w: incomplete multipart closing boundary: %v", ErrIntegrity, err)
	}
	if n, err := io.Copy(io.Discard, io.LimitReader(br, 65)); err != nil || n > 64 {
		return res, fmt.Errorf("%w: incomplete or excessive multipart epilogue", ErrIntegrity)
	}
	trimmedTail := bytes.TrimSuffix(bytes.TrimSuffix(tailReader.tail, []byte("\r\n")), []byte("\n"))
	if !bytes.HasSuffix(trimmedTail, append([]byte("\r\n"), closingMarker...)) &&
		!bytes.HasSuffix(trimmedTail, append([]byte("\n"), closingMarker...)) {
		return res, fmt.Errorf("%w: export stream missing closing boundary --<boundary>--", ErrIntegrity)
	}

	var manifest SandboxExportManifest
	if err := json.Unmarshal(manifestRaw, &manifest); err != nil {
		return res, fmt.Errorf("%w: decode export manifest: %v", ErrIntegrity, err)
	}
	actualSHA := hex.EncodeToString(hasher.Sum(nil))
	if err := validateExportManifest(manifest, sandboxID, expectedPodUID, archiveBytes, actualSHA); err != nil {
		return res, fmt.Errorf("%w: %v", ErrIntegrity, err)
	}

	cleanupTmp = false
	res = ExportDownloadResult{
		ArchivePath:   tmpPath,
		ArchiveBytes:  archiveBytes,
		ArchiveSHA256: actualSHA,
		ManifestRaw:   manifestRaw,
		Manifest:      manifest,
	}
	return res, nil
}

func checkMultipartPart(p *multipart.Part, expectedName, expectedMediaType string) error {
	mediaType, _, err := mime.ParseMediaType(p.Header.Get("Content-Type"))
	if err != nil || mediaType != expectedMediaType {
		return fmt.Errorf("unexpected %s Content-Type %q", expectedName, p.Header.Get("Content-Type"))
	}
	disp, params, err := mime.ParseMediaType(p.Header.Get("Content-Disposition"))
	if err != nil || disp != "attachment" || params["name"] != expectedName {
		return fmt.Errorf("unexpected %s Content-Disposition %q", expectedName, p.Header.Get("Content-Disposition"))
	}
	return nil
}

func validateExportManifest(m SandboxExportManifest, sandboxID, expectedPodUID string, archiveBytes int64, archiveSHA256 string) error {
	if m.ManifestVersion != "v1" {
		return fmt.Errorf("unexpected manifestVersion %q", m.ManifestVersion)
	}
	if !m.Complete {
		return errors.New("manifest complete=false")
	}
	if m.Source != "sandbox" {
		return fmt.Errorf("unexpected manifest source %q", m.Source)
	}
	if m.SandboxID != sandboxID {
		return fmt.Errorf("manifest sandboxId %q != expected %q", m.SandboxID, sandboxID)
	}
	if strings.TrimSpace(m.PodUID) == "" {
		return errors.New("manifest podUid is empty")
	}
	if expectedPodUID != "" && m.PodUID != expectedPodUID {
		return fmt.Errorf("manifest podUid %q != expected %q", m.PodUID, expectedPodUID)
	}
	if m.ArchiveBytes != archiveBytes {
		return fmt.Errorf("manifest archiveBytes %d != actual %d", m.ArchiveBytes, archiveBytes)
	}
	if m.ArchiveSHA256 != archiveSHA256 {
		return fmt.Errorf("manifest archiveSha256 %s != actual %s", m.ArchiveSHA256, archiveSHA256)
	}
	if m.EntryCount != len(m.Entries) {
		return fmt.Errorf("manifest entryCount %d != len(entries) %d", m.EntryCount, len(m.Entries))
	}
	return nil
}
