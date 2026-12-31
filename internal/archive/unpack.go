package archive

import (
	"archive/tar"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/OutsrYingq/apsbx/internal/apclient"
)

const (
	DefaultMaxExportUncompressedBytes int64 = 256 * 1024 * 1024
	DefaultMaxExportEntries                 = 100000
)

type ExtractOptions struct {
	OutDir               string
	Overwrite            bool
	ArchiveOnly          bool
	MaxUncompressedBytes int64
}

type ExtractResult struct {
	VerifiedEntries   int      `json:"verifiedEntries"`
	ExtractedFiles    int      `json:"extractedFiles"`
	ExtractedDirs     int      `json:"extractedDirs"`
	ExtractedSymlinks int      `json:"extractedSymlinks"`
	UncompressedBytes int64    `json:"uncompressedBytes"`
	SamplePaths       []string `json:"samplePaths,omitempty"`
}

// VerifyAndExtractExport performs a strict two-phase verification and extraction:
// Phase 1 verifies every tar entry against manifest.Entries, enforces path/size/duplicate bounds,
// and validates the full symlink graph BEFORE touching outDir.
// Phase 2 (unless ArchiveOnly=true) checks no-overwrite conflicts up front and atomically commits files.
func VerifyAndExtractExport(archivePath string, manifest apclient.SandboxExportManifest, opts ExtractOptions) (ExtractResult, error) {
	var res ExtractResult
	maxUncomp := opts.MaxUncompressedBytes
	if maxUncomp <= 0 {
		maxUncomp = DefaultMaxExportUncompressedBytes
	}

	manifestMap := make(map[string]apclient.SandboxExportManifestEntry, len(manifest.Entries))
	for _, e := range manifest.Entries {
		if err := ValidateSafeArchivePath(e.Path); err != nil {
			return res, fmt.Errorf("%w: manifest path %q invalid: %v", apclient.ErrIntegrity, e.Path, err)
		}
		if _, dup := manifestMap[e.Path]; dup {
			return res, fmt.Errorf("%w: duplicate manifest path %q", apclient.ErrIntegrity, e.Path)
		}
		manifestMap[e.Path] = e
	}

	// Phase 1: Full verification pass over tar.gz (zero writes to outDir).
	seenEntries := make(map[string]struct{}, len(manifest.Entries))
	symlinks := map[string]string{}
	var totalUncomp int64

	if err := scanTarGz(archivePath, func(hdr *tar.Header, tr io.Reader) error {
		cleanName := strings.TrimSuffix(hdr.Name, "/")
		if err := ValidateSafeArchivePath(cleanName); err != nil {
			return fmt.Errorf("%w: tar entry %q invalid: %v", apclient.ErrIntegrity, hdr.Name, err)
		}
		if _, dup := seenEntries[cleanName]; dup {
			return fmt.Errorf("%w: duplicate tar entry %q", apclient.ErrIntegrity, cleanName)
		}
		if len(seenEntries) >= DefaultMaxExportEntries {
			return fmt.Errorf("%w: archive exceeded max entry count %d", apclient.ErrIntegrity, DefaultMaxExportEntries)
		}

		expected, ok := manifestMap[cleanName]
		if !ok {
			return fmt.Errorf("%w: tar entry %q missing from manifest", apclient.ErrIntegrity, cleanName)
		}
		gotMode := fmt.Sprintf("%04o", hdr.Mode&0o7777)

		switch hdr.Typeflag {
		case tar.TypeDir:
			if expected.Kind != "directory" {
				return fmt.Errorf("%w: entry %q kind mismatch: tar=directory manifest=%s", apclient.ErrIntegrity, cleanName, expected.Kind)
			}
			if expected.Mode != "" && expected.Mode != gotMode {
				return fmt.Errorf("%w: dir %q mode mismatch: tar=%s manifest=%s", apclient.ErrIntegrity, cleanName, gotMode, expected.Mode)
			}
		case tar.TypeReg:
			if expected.Kind != "file" {
				return fmt.Errorf("%w: entry %q kind mismatch: tar=file manifest=%s", apclient.ErrIntegrity, cleanName, expected.Kind)
			}
			if hdr.Size < 0 || hdr.Size != expected.Size {
				return fmt.Errorf("%w: file %q size mismatch: tar=%d manifest=%d", apclient.ErrIntegrity, cleanName, hdr.Size, expected.Size)
			}
			if totalUncomp+hdr.Size > maxUncomp {
				return fmt.Errorf("%w: uncompressed export size exceeded %d byte bound", apclient.ErrIntegrity, maxUncomp)
			}
			if expected.Mode != "" && expected.Mode != gotMode {
				return fmt.Errorf("%w: file %q mode mismatch: tar=%s manifest=%s", apclient.ErrIntegrity, cleanName, gotMode, expected.Mode)
			}
			hasher := sha256.New()
			n, err := io.Copy(hasher, io.LimitReader(tr, hdr.Size+1))
			if err != nil {
				return fmt.Errorf("%w: read tar file %q: %v", apclient.ErrIntegrity, cleanName, err)
			}
			if n != hdr.Size {
				return fmt.Errorf("%w: tar file %q truncated (%d != %d)", apclient.ErrIntegrity, cleanName, n, hdr.Size)
			}
			actualSHA := hex.EncodeToString(hasher.Sum(nil))
			if expected.SHA256 != actualSHA {
				return fmt.Errorf("%w: file %q sha256 mismatch: tar=%s manifest=%s", apclient.ErrIntegrity, cleanName, actualSHA, expected.SHA256)
			}
			totalUncomp += n
		case tar.TypeSymlink:
			if expected.Kind != "symlink" {
				return fmt.Errorf("%w: entry %q kind mismatch: tar=symlink manifest=%s", apclient.ErrIntegrity, cleanName, expected.Kind)
			}
			if err := ValidateSafeRelativeSymlink(cleanName, hdr.Linkname); err != nil {
				return fmt.Errorf("%w: symlink %q unsafe target %q: %v", apclient.ErrIntegrity, cleanName, hdr.Linkname, err)
			}
			if expected.LinkTarget != hdr.Linkname {
				return fmt.Errorf("%w: symlink %q target mismatch: tar=%q manifest=%q", apclient.ErrIntegrity, cleanName, hdr.Linkname, expected.LinkTarget)
			}
			symlinks[cleanName] = hdr.Linkname
		default:
			return fmt.Errorf("%w: unsupported tar entry type %d for %q", apclient.ErrIntegrity, hdr.Typeflag, cleanName)
		}

		seenEntries[cleanName] = struct{}{}
		return nil
	}); err != nil {
		return res, err
	}

	if len(seenEntries) != len(manifestMap) {
		return res, fmt.Errorf("%w: archive entry count %d != manifest entry count %d", apclient.ErrIntegrity, len(seenEntries), len(manifestMap))
	}
	if manifest.UncompressedBytes != totalUncomp {
		return res, fmt.Errorf("%w: uncompressed bytes %d != manifest %d", apclient.ErrIntegrity, totalUncomp, manifest.UncompressedBytes)
	}
	if err := ValidateArchiveSymlinkGraph(seenEntries, symlinks); err != nil {
		return res, fmt.Errorf("%w: %v", apclient.ErrIntegrity, err)
	}

	res.VerifiedEntries = len(seenEntries)
	res.UncompressedBytes = totalUncomp

	if opts.ArchiveOnly {
		return res, nil
	}
	if strings.TrimSpace(opts.OutDir) == "" {
		return res, errors.New("outDir is required unless archive-only mode is selected")
	}

	// Phase 2a: Pre-check overwrite conflicts so we never leave half-extracted trees on conflict.
	if !opts.Overwrite {
		for _, e := range manifest.Entries {
			if e.Kind == "directory" {
				continue
			}
			dstPath := filepath.Join(opts.OutDir, filepath.FromSlash(e.Path))
			if _, err := os.Lstat(dstPath); err == nil {
				return res, fmt.Errorf("%w: %s (pass --overwrite to replace)", apclient.ErrLocalExists, dstPath)
			} else if !errors.Is(err, os.ErrNotExist) {
				return res, fmt.Errorf("stat destination %q: %w", dstPath, err)
			}
		}
	}

	if err := os.MkdirAll(opts.OutDir, 0o755); err != nil {
		return res, fmt.Errorf("create output directory: %w", err)
	}

	// Phase 2b: Extract verified archive cleanly (dirs, atomic files, then symlinks).
	var pendingSymlinks []struct {
		dst    string
		target string
		rel    string
	}
	if err := scanTarGz(archivePath, func(hdr *tar.Header, tr io.Reader) error {
		cleanName := strings.TrimSuffix(hdr.Name, "/")
		dstPath := filepath.Join(opts.OutDir, filepath.FromSlash(cleanName))

		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(dstPath, 0o755); err != nil {
				return fmt.Errorf("create dir %q: %w", cleanName, err)
			}
			res.ExtractedDirs++
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
				return fmt.Errorf("create parent dir for %q: %w", cleanName, err)
			}
			perm := os.FileMode(hdr.Mode & 0o777)
			if perm == 0 {
				perm = 0o644
			}
			if err := writeFileAtomicFromReader(dstPath, tr, hdr.Size, perm); err != nil {
				return fmt.Errorf("extract file %q: %w", cleanName, err)
			}
			res.ExtractedFiles++
			if len(res.SamplePaths) < maxIncludedSamples {
				res.SamplePaths = append(res.SamplePaths, cleanName)
			}
		case tar.TypeSymlink:
			pendingSymlinks = append(pendingSymlinks, struct {
				dst    string
				target string
				rel    string
			}{dst: dstPath, target: hdr.Linkname, rel: cleanName})
		}
		return nil
	}); err != nil {
		return res, err
	}

	for _, sym := range pendingSymlinks {
		if err := os.MkdirAll(filepath.Dir(sym.dst), 0o755); err != nil {
			return res, fmt.Errorf("create parent dir for symlink %q: %w", sym.rel, err)
		}
		if opts.Overwrite {
			_ = os.Remove(sym.dst)
		}
		target := sym.target
		if runtime.GOOS == "windows" {
			target = filepath.FromSlash(sym.target)
		}
		if err := os.Symlink(target, sym.dst); err != nil {
			if runtime.GOOS == "windows" {
				return res, fmt.Errorf("create symlink %q -> %q failed on Windows (enable Developer Mode or use --archive-only): %w", sym.rel, sym.target, err)
			}
			return res, fmt.Errorf("create symlink %q -> %q: %w", sym.rel, sym.target, err)
		}
		res.ExtractedSymlinks++
	}

	return res, nil
}

func scanTarGz(archivePath string, fn func(hdr *tar.Header, tr io.Reader) error) error {
	f, err := os.Open(archivePath)
	if err != nil {
		return fmt.Errorf("open archive: %w", err)
	}
	defer f.Close()

	gr, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("%w: invalid gzip archive: %v", apclient.ErrIntegrity, err)
	}
	defer gr.Close()

	tr := tar.NewReader(gr)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("%w: corrupt tar stream: %v", apclient.ErrIntegrity, err)
		}
		if err := fn(hdr, tr); err != nil {
			return err
		}
	}
	return nil
}

func writeFileAtomicFromReader(dstPath string, r io.Reader, expectedSize int64, perm os.FileMode) error {
	dir := filepath.Dir(dstPath)
	tmp, err := os.CreateTemp(dir, ".apsbx-ex-*")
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

	n, err := io.Copy(tmp, io.LimitReader(r, expectedSize+1))
	if err != nil {
		return err
	}
	if n != expectedSize {
		return fmt.Errorf("%w: extracted size mismatch (%d != %d)", apclient.ErrIntegrity, n, expectedSize)
	}
	if runtime.GOOS != "windows" {
		_ = tmp.Chmod(perm)
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, dstPath); err != nil {
		return err
	}
	cleanup = false
	return nil
}
