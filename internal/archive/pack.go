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
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

const (
	DefaultMaxUploadCompressedBytes   int64 = 128 * 1024 * 1024
	DefaultMaxUploadUncompressedBytes int64 = 512 * 1024 * 1024
	maxExcludedSamples                      = 20
	maxIncludedSamples                      = 20
)

type PackOptions struct {
	DisableDefaultExcludes bool
	DisableGitignore       bool
	Only                   []string
	Includes               []string
	Excludes               []string
	DryRun                 bool
	MaxCompressedBytes     int64
	MaxUncompressedBytes   int64
}

type PackResult struct {
	ArchivePath       string         `json:"-"`
	CompressedBytes   int64          `json:"compressedBytes"`
	UncompressedBytes int64          `json:"uncompressedBytes"`
	EntryCount        int            `json:"entryCount"`
	FileCount         int            `json:"fileCount"`
	SHA256            string         `json:"sha256,omitempty"`
	IncludedSamples   []string       `json:"includedSamples,omitempty"`
	ExcludedCounts    map[string]int `json:"excludedCounts,omitempty"`
	ExcludedSamples   []string       `json:"excludedSamples,omitempty"`
}

type packedItem struct {
	relPath    string
	absPath    string
	mode       os.FileMode
	size       int64
	modTime    time.Time
	isDir      bool
	isSymlink  bool
	linkTarget string
}

// PackDir deterministically packs srcDir into a temporary tar.gz archive (unless DryRun=true),
// enforcing secret/cache exclusions, symlink containment, and compressed/uncompressed bounds.
func PackDir(srcDir string, opts PackOptions) (PackResult, error) {
	var res PackResult
	info, err := os.Stat(srcDir)
	if err != nil {
		return res, fmt.Errorf("stat source directory: %w", err)
	}
	if !info.IsDir() {
		return res, fmt.Errorf("source path %q is not a directory", srcDir)
	}

	maxComp := opts.MaxCompressedBytes
	if maxComp <= 0 {
		maxComp = DefaultMaxUploadCompressedBytes
	}
	maxUncomp := opts.MaxUncompressedBytes
	if maxUncomp <= 0 {
		maxUncomp = DefaultMaxUploadUncompressedBytes
	}

	matcher := NewMatcher(opts.DisableDefaultExcludes, opts.DisableGitignore, opts.Only, opts.Includes, opts.Excludes)
	excludedCounts := map[string]int{}
	var excludedSamples []string
	var items []packedItem
	entrySet := map[string]struct{}{}
	symlinks := map[string]string{}

	var walk func(absDir, relDir string) error
	walk = func(absDir, relDir string) error {
		if err := matcher.LoadGitignore(absDir, relDir); err != nil {
			return err
		}
		dirEntries, err := os.ReadDir(absDir)
		if err != nil {
			return fmt.Errorf("read directory %q: %w", relDir, err)
		}
		sort.Slice(dirEntries, func(i, j int) bool {
			return dirEntries[i].Name() < dirEntries[j].Name()
		})

		for _, de := range dirEntries {
			name := de.Name()
			if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\\x00") {
				return fmt.Errorf("unsafe filename %q in directory %q", name, relDir)
			}
			relPath := name
			if relDir != "" {
				relPath = relDir + "/" + name
			}
			absPath := filepath.Join(absDir, name)

			linfo, err := os.Lstat(absPath)
			if err != nil {
				return fmt.Errorf("lstat %q: %w", relPath, err)
			}
			mode := linfo.Mode()
			isDir := mode.IsDir()
			isSymlink := mode&os.ModeSymlink != 0

			if excluded, reason := matcher.ShouldExclude(relPath, isDir); excluded {
				excludedCounts[reason]++
				if len(excludedSamples) < maxExcludedSamples {
					sample := relPath
					if isDir {
						sample += "/"
					}
					excludedSamples = append(excludedSamples, sample+" ("+reason+")")
				}
				continue
			}

			if err := ValidateSafeArchivePath(relPath); err != nil {
				return fmt.Errorf("unsafe path %q: %w", relPath, err)
			}

			switch {
			case isDir:
				entrySet[relPath] = struct{}{}
				items = append(items, packedItem{
					relPath: relPath,
					absPath: absPath,
					mode:    mode,
					modTime: linfo.ModTime().UTC(),
					isDir:   true,
				})
				if err := walk(absPath, relPath); err != nil {
					return err
				}
			case isSymlink:
				rawTarget, err := os.Readlink(absPath)
				if err != nil {
					return fmt.Errorf("readlink %q: %w", relPath, err)
				}
				target := rawTarget
				if runtime.GOOS == "windows" {
					if filepath.IsAbs(rawTarget) || filepath.VolumeName(rawTarget) != "" || strings.HasPrefix(rawTarget, `\\`) {
						return fmt.Errorf("symlink %q points outside upload root (%q); exclude it or replace with a relative symlink", relPath, rawTarget)
					}
					target = filepath.ToSlash(rawTarget)
				}
				if err := ValidateSafeRelativeSymlink(relPath, target); err != nil {
					return fmt.Errorf("symlink %q points outside upload root (%q): %w", relPath, rawTarget, err)
				}
				entrySet[relPath] = struct{}{}
				symlinks[relPath] = target
				items = append(items, packedItem{
					relPath:    relPath,
					absPath:    absPath,
					mode:       mode,
					modTime:    linfo.ModTime().UTC(),
					isSymlink:  true,
					linkTarget: target,
				})
			case mode.IsRegular():
				res.UncompressedBytes += linfo.Size()
				if res.UncompressedBytes > maxUncomp {
					return fmt.Errorf("uncompressed upload size exceeded limit %d bytes at %q; narrow scope or add --exclude", maxUncomp, relPath)
				}
				res.FileCount++
				entrySet[relPath] = struct{}{}
				if len(res.IncludedSamples) < maxIncludedSamples {
					res.IncludedSamples = append(res.IncludedSamples, relPath)
				}
				items = append(items, packedItem{
					relPath: relPath,
					absPath: absPath,
					mode:    mode,
					size:    linfo.Size(),
					modTime: linfo.ModTime().UTC(),
				})
			default:
				return fmt.Errorf("unsupported special file %q (mode=%s); exclude it explicitly", relPath, mode.String())
			}
		}
		return nil
	}

	if err := walk(srcDir, ""); err != nil {
		return res, err
	}
	if err := ValidateArchiveSymlinkGraph(entrySet, symlinks); err != nil {
		return res, fmt.Errorf("unsafe symlink graph in upload source: %w", err)
	}

	res.EntryCount = len(items)
	if len(excludedCounts) > 0 {
		res.ExcludedCounts = excludedCounts
		res.ExcludedSamples = excludedSamples
	}
	if opts.DryRun {
		return res, nil
	}

	tmpFile, err := os.CreateTemp("", "apsbx-upload-*.tar.gz")
	if err != nil {
		return res, fmt.Errorf("create temp upload archive: %w", err)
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
	cw := &countingWriter{w: io.MultiWriter(tmpFile, hasher), limit: maxComp}
	gw, err := gzip.NewWriterLevel(cw, gzip.DefaultCompression)
	if err != nil {
		return res, fmt.Errorf("init gzip writer: %w", err)
	}
	tw := tar.NewWriter(gw)

	for _, it := range items {
		switch {
		case it.isDir:
			hdr := &tar.Header{
				Name:     it.relPath,
				Typeflag: tar.TypeDir,
				Mode:     0o755,
				ModTime:  it.modTime,
			}
			if err := tw.WriteHeader(hdr); err != nil {
				return res, fmt.Errorf("write tar dir header %q: %w", it.relPath, err)
			}
		case it.isSymlink:
			hdr := &tar.Header{
				Name:     it.relPath,
				Typeflag: tar.TypeSymlink,
				Linkname: it.linkTarget,
				Mode:     0o777,
				ModTime:  it.modTime,
			}
			if err := tw.WriteHeader(hdr); err != nil {
				return res, fmt.Errorf("write tar symlink header %q: %w", it.relPath, err)
			}
		default:
			perm := int64(it.mode.Perm())
			if runtime.GOOS == "windows" {
				// Windows has no POSIX execute bit; keep readable regular files normalized to 0644
				// (or 0755 for obvious shell scripts with shebang / .sh extension).
				perm = normalizeWindowsFilePerm(it.absPath, it.relPath)
			}
			hdr := &tar.Header{
				Name:     it.relPath,
				Typeflag: tar.TypeReg,
				Size:     it.size,
				Mode:     perm,
				ModTime:  it.modTime,
			}
			if err := tw.WriteHeader(hdr); err != nil {
				return res, fmt.Errorf("write tar file header %q: %w", it.relPath, err)
			}
			f, err := os.Open(it.absPath)
			if err != nil {
				return res, fmt.Errorf("open source file %q: %w", it.relPath, err)
			}
			n, copyErr := io.Copy(tw, io.LimitReader(f, it.size+1))
			closeErr := f.Close()
			if copyErr != nil {
				return res, fmt.Errorf("pack file %q: %w", it.relPath, copyErr)
			}
			if closeErr != nil {
				return res, fmt.Errorf("close source file %q: %w", it.relPath, closeErr)
			}
			if n != it.size {
				return res, fmt.Errorf("source file %q changed size during packing (%d != %d)", it.relPath, n, it.size)
			}
		}
	}

	if err := tw.Close(); err != nil {
		return res, fmt.Errorf("finalize tar archive: %w", err)
	}
	if err := gw.Close(); err != nil {
		return res, fmt.Errorf("finalize gzip archive: %w", err)
	}
	if err := tmpFile.Sync(); err != nil {
		return res, fmt.Errorf("sync upload archive: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		return res, fmt.Errorf("close upload archive: %w", err)
	}

	cleanupTmp = false
	res.ArchivePath = tmpPath
	res.CompressedBytes = cw.written
	res.SHA256 = hex.EncodeToString(hasher.Sum(nil))
	return res, nil
}

func normalizeWindowsFilePerm(absPath, relPath string) int64 {
	if strings.HasSuffix(strings.ToLower(relPath), ".sh") {
		return 0o755
	}
	f, err := os.Open(absPath)
	if err != nil {
		return 0o644
	}
	defer f.Close()
	var buf [2]byte
	if n, _ := f.Read(buf[:]); n == 2 && buf[0] == '#' && buf[1] == '!' {
		return 0o755
	}
	return 0o644
}

type countingWriter struct {
	w       io.Writer
	limit   int64
	written int64
}

func (c *countingWriter) Write(p []byte) (int, error) {
	if c.written+int64(len(p)) > c.limit {
		return 0, fmt.Errorf("compressed upload archive exceeded limit %d bytes; narrow scope or add --exclude", c.limit)
	}
	n, err := c.w.Write(p)
	c.written += int64(n)
	return n, err
}

// HashFile computes SHA-256 and exact byte length for a single regular local file.
func HashFile(filePath string, maxBytes int64) (int64, string, error) {
	info, err := os.Lstat(filePath)
	if err != nil {
		return 0, "", fmt.Errorf("stat file: %w", err)
	}
	if !info.Mode().IsRegular() {
		return 0, "", fmt.Errorf("%q is not a regular file (mode=%s)", filePath, info.Mode())
	}
	if maxBytes > 0 && info.Size() > maxBytes {
		return 0, "", fmt.Errorf("file size %d exceeds upload limit %d bytes", info.Size(), maxBytes)
	}
	f, err := os.Open(filePath)
	if err != nil {
		return 0, "", fmt.Errorf("open file: %w", err)
	}
	defer f.Close()

	hasher := sha256.New()
	n, err := io.Copy(hasher, io.LimitReader(f, maxBytes+1))
	if err != nil {
		return 0, "", fmt.Errorf("hash file: %w", err)
	}
	if maxBytes > 0 && n > maxBytes {
		return 0, "", fmt.Errorf("file size exceeded upload limit %d bytes", maxBytes)
	}
	return n, hex.EncodeToString(hasher.Sum(nil)), nil
}

// Path and symlink safety helpers shared by packing and export verification.

func ValidateSafeArchivePath(p string) error {
	if p == "" || strings.HasPrefix(p, "/") || strings.Contains(p, "\\") || strings.ContainsRune(p, 0) {
		return errors.New("path must be relative POSIX without NUL or backslash")
	}
	parts := strings.Split(p, "/")
	for _, seg := range parts {
		if seg == "" || seg == "." || seg == ".." {
			return errors.New("path contains empty or dot segment")
		}
	}
	return nil
}

func ValidateSafeRelativeSymlink(entryPath, target string) error {
	if target == "" || strings.HasPrefix(target, "/") || strings.Contains(target, "\\") || strings.ContainsRune(target, 0) {
		return errors.New("symlink target must be relative POSIX")
	}
	resolved := path.Clean(path.Join(path.Dir(entryPath), target))
	if resolved == ".." || strings.HasPrefix(resolved, "../") || strings.HasPrefix(resolved, "/") {
		return errors.New("symlink escapes archive root")
	}
	return nil
}

// ValidateArchiveSymlinkGraph rejects:
//  1. Any entry placed beneath a symlink ancestor;
//  2. Any symlink chain that escapes archive root when resolving intermediate symlinks
//     component-by-component or forms a cycle.
func ValidateArchiveSymlinkGraph(entries map[string]struct{}, symlinks map[string]string) error {
	if len(symlinks) == 0 {
		return nil
	}
	for entry := range entries {
		parts := strings.Split(entry, "/")
		for i := 1; i < len(parts); i++ {
			anc := strings.Join(parts[:i], "/")
			if _, isLink := symlinks[anc]; isLink {
				return fmt.Errorf("archive entry %q lies beneath symlink %q", entry, anc)
			}
		}
	}
	for linkPath := range symlinks {
		if err := resolveSymlinkWithinRoot(linkPath, symlinks); err != nil {
			return fmt.Errorf("symlink %q unsafe graph: %w", linkPath, err)
		}
	}
	return nil
}

func resolveSymlinkWithinRoot(startPath string, symlinks map[string]string) error {
	const maxHops = 16
	baseDir := path.Dir(startPath)
	if baseDir == "." {
		baseDir = ""
	}
	remaining := strings.Split(symlinks[startPath], "/")
	var stack []string
	if baseDir != "" {
		stack = strings.Split(baseDir, "/")
	}
	hops := 0
	for len(remaining) > 0 {
		seg := remaining[0]
		remaining = remaining[1:]
		switch seg {
		case "", ".":
			continue
		case "..":
			if len(stack) == 0 {
				return errors.New("escapes archive root")
			}
			stack = stack[:len(stack)-1]
		default:
			stack = append(stack, seg)
			cur := strings.Join(stack, "/")
			if target, isLink := symlinks[cur]; isLink {
				hops++
				if hops > maxHops {
					return errors.New("symlink cycle or excessive indirection")
				}
				if strings.HasPrefix(target, "/") || strings.Contains(target, "\\") || strings.ContainsRune(target, 0) {
					return errors.New("absolute or invalid symlink target in chain")
				}
				stack = stack[:len(stack)-1]
				remaining = append(strings.Split(target, "/"), remaining...)
			}
		}
	}
	return nil
}
