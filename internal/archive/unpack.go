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
	DefaultMaxExportUncompressedBytes int64 = 512 * 1024 * 1024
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

	// Phase 2a: Ensure outDir itself is a safe non-symlink root and pre-check existing local targets/symlinks
	// so we never follow pre-existing local symlinks outside outDir or leave half-extracted trees on conflict.
	if err := validateExistingOutDirBoundary(opts.OutDir, manifest.Entries, opts.Overwrite); err != nil {
		return res, err
	}
	if err := ensureSafeOutDirRoot(opts.OutDir); err != nil {
		return res, err
	}

	// Phase 2b: Extract verified archive cleanly (dirs, atomic files, then symlinks).
	var pendingSymlinks []struct {
		dst    string
		target string
		rel    string
	}
	if err := scanTarGz(archivePath, func(hdr *tar.Header, tr io.Reader) error {
		cleanName := strings.TrimSuffix(hdr.Name, "/")

		switch hdr.Typeflag {
		case tar.TypeDir:
			if _, err := ensureSafeSubdirPath(opts.OutDir, cleanName); err != nil {
				return fmt.Errorf("create dir %q: %w", cleanName, err)
			}
			res.ExtractedDirs++
		case tar.TypeReg:
			parentRel := filepath.ToSlash(filepath.Dir(filepath.FromSlash(cleanName)))
			parentAbs, err := ensureSafeSubdirPath(opts.OutDir, parentRel)
			if err != nil {
				return fmt.Errorf("create parent dir for %q: %w", cleanName, err)
			}
			dstPath := filepath.Join(parentAbs, filepath.Base(filepath.FromSlash(cleanName)))
			if err := checkDestinationNonDir(dstPath); err != nil {
				return fmt.Errorf("extract file %q: %w", cleanName, err)
			}
			perm := os.FileMode(hdr.Mode & 0o777)
			if perm == 0 {
				perm = 0o644
			}
			if err := writeFileAtomicFromReader(dstPath, tr, hdr.Size, perm, opts.Overwrite); err != nil {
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
			}{dst: filepath.Join(opts.OutDir, filepath.FromSlash(cleanName)), target: hdr.Linkname, rel: cleanName})
		}
		return nil
	}); err != nil {
		return res, err
	}

	for _, sym := range pendingSymlinks {
		parentRel := filepath.ToSlash(filepath.Dir(filepath.FromSlash(sym.rel)))
		parentAbs, err := ensureSafeSubdirPath(opts.OutDir, parentRel)
		if err != nil {
			return res, fmt.Errorf("create parent dir for symlink %q: %w", sym.rel, err)
		}
		dstPath := filepath.Join(parentAbs, filepath.Base(filepath.FromSlash(sym.rel)))
		if opts.Overwrite {
			if info, err := os.Lstat(dstPath); err == nil {
				if info.IsDir() {
					return res, fmt.Errorf("%w: cannot replace existing directory %q with symlink %q", apclient.ErrIntegrity, dstPath, sym.rel)
				}
				_ = os.Remove(dstPath)
			}
		}
		target := sym.target
		if runtime.GOOS == "windows" {
			target = filepath.FromSlash(sym.target)
		}
		if err := os.Symlink(target, dstPath); err != nil {
			if !opts.Overwrite && errors.Is(err, os.ErrExist) {
				return res, fmt.Errorf("%w: %s (pass --overwrite to replace)", apclient.ErrLocalExists, dstPath)
			}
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

func writeFileAtomicFromReader(dstPath string, r io.Reader, expectedSize int64, perm os.FileMode, overwrite bool) error {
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
	if err := apclient.CommitTempFile(tmpPath, dstPath, overwrite, perm); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func validateExistingOutDirBoundary(outDir string, entries []apclient.SandboxExportManifestEntry, overwrite bool) error {
	if info, err := os.Lstat(outDir); err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: export outDir %q is a symlink; use a real directory", apclient.ErrIntegrity, outDir)
		}
		if !info.IsDir() {
			return fmt.Errorf("%w: export outDir %q is not a directory", apclient.ErrIntegrity, outDir)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("lstat outDir %q: %w", outDir, err)
	} else {
		// outDir does not exist yet: no existing files or interior symlinks to collide with.
		return nil
	}

	// Check every ancestor component and destination path under existing outDir.
	checkedDirs := map[string]struct{}{}
	for _, e := range entries {
		parts := strings.Split(e.Path, "/")
		dirLimit := len(parts) - 1
		if e.Kind == "directory" {
			dirLimit = len(parts)
		}
		cur := outDir
		relAcc := ""
		for i := 0; i < dirLimit; i++ {
			if relAcc == "" {
				relAcc = parts[i]
			} else {
				relAcc += "/" + parts[i]
			}
			cur = filepath.Join(cur, parts[i])
			if _, ok := checkedDirs[relAcc]; ok {
				continue
			}
			info, err := os.Lstat(cur)
			if errors.Is(err, os.ErrNotExist) {
				break
			}
			if err != nil {
				return fmt.Errorf("lstat destination dir %q: %w", cur, err)
			}
			if info.Mode()&os.ModeSymlink != 0 {
				return fmt.Errorf("%w: refusing to traverse existing local symlink directory %q inside outDir", apclient.ErrIntegrity, relAcc)
			}
			if !info.IsDir() {
				return fmt.Errorf("%w: existing non-directory %q conflicts with export directory path", apclient.ErrIntegrity, relAcc)
			}
			checkedDirs[relAcc] = struct{}{}
		}

		if e.Kind == "directory" {
			continue
		}
		dstPath := filepath.Join(outDir, filepath.FromSlash(e.Path))
		if info, err := os.Lstat(dstPath); err == nil {
			if !overwrite {
				return fmt.Errorf("%w: %s (pass --overwrite to replace)", apclient.ErrLocalExists, dstPath)
			}
			if info.IsDir() {
				return fmt.Errorf("%w: cannot overwrite existing directory %q with %s %q", apclient.ErrIntegrity, dstPath, e.Kind, e.Path)
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("lstat destination %q: %w", dstPath, err)
		}
	}
	return nil
}

func ensureSafeOutDirRoot(outDir string) error {
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return fmt.Errorf("create output directory: %w", err)
	}
	info, err := os.Lstat(outDir)
	if err != nil {
		return fmt.Errorf("lstat output directory: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("%w: output directory %q is not a real directory", apclient.ErrIntegrity, outDir)
	}
	return nil
}

func ensureSafeSubdirPath(outDir, relDir string) (string, error) {
	relDir = strings.Trim(strings.TrimSpace(relDir), "/")
	if relDir == "" || relDir == "." {
		return outDir, nil
	}
	cur := outDir
	for _, seg := range strings.Split(relDir, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return "", fmt.Errorf("%w: unsafe relative dir segment %q", apclient.ErrIntegrity, seg)
		}
		cur = filepath.Join(cur, seg)
		info, err := os.Lstat(cur)
		if errors.Is(err, os.ErrNotExist) {
			if mkErr := os.Mkdir(cur, 0o755); mkErr != nil && !errors.Is(mkErr, os.ErrExist) {
				return "", mkErr
			}
			info, err = os.Lstat(cur)
		}
		if err != nil {
			return "", err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("%w: refusing to traverse local symlink %q", apclient.ErrIntegrity, cur)
		}
		if !info.IsDir() {
			return "", fmt.Errorf("%w: path component %q is not a directory", apclient.ErrIntegrity, cur)
		}
	}
	return cur, nil
}

func checkDestinationNonDir(dstPath string) error {
	info, err := os.Lstat(dstPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.IsDir() {
		return fmt.Errorf("%w: cannot replace existing directory %q with file", apclient.ErrIntegrity, dstPath)
	}
	return nil
}
