package archive

import (
	"archive/tar"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/OutsrYingq/apsbx/internal/apclient"
)

func TestPackDirSecretAndGitignoreExclusions(t *testing.T) {
	root := t.TempDir()
	mustWrite := func(rel, content string) {
		t.Helper()
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	mustWrite(".gitignore", "build/\n*.log\n")
	mustWrite("main.go", "package main\n")
	mustWrite(".env", "SECRET=nope\n")
	mustWrite(".env.local", "SECRET2=nope\n")
	mustWrite(".env.example", "SAFE=placeholder\n")
	mustWrite("certs/server.pem", "PRIVATE")
	mustWrite("certs/priv.key", "PRIVATE")
	mustWrite(".git/config", "[core]\n")
	mustWrite(".ssh/id_rsa", "SSHKEY")
	mustWrite("node_modules/pkg/index.js", "x")
	mustWrite("build/out.bin", "ignored")
	mustWrite("debug.log", "ignored")

	dry, err := PackDir(root, PackOptions{DryRun: true})
	if err != nil {
		t.Fatalf("PackDir dry-run: %v", err)
	}
	if dry.ArchivePath != "" {
		t.Fatalf("expected empty archive path in dry-run, got %s", dry.ArchivePath)
	}

	packed, err := PackDir(root, PackOptions{})
	if err != nil {
		t.Fatalf("PackDir: %v", err)
	}
	defer os.Remove(packed.ArchivePath)

	gotFiles := listTarEntries(t, packed.ArchivePath)
	for _, mustHave := range []string{"main.go", ".env.example", ".gitignore"} {
		if !gotFiles[mustHave] {
			t.Errorf("expected %q to be included, got %v", mustHave, gotFiles)
		}
	}
	for _, mustExclude := range []string{
		".env", ".env.local", "certs/server.pem", "certs/priv.key",
		".git/config", ".ssh/id_rsa", "node_modules/pkg/index.js",
		"build/out.bin", "debug.log",
	} {
		if gotFiles[mustExclude] {
			t.Errorf("expected %q to be excluded, but it was packed!", mustExclude)
		}
	}

	// Explicit --include overrides default exclusion for a specific file without opening other secrets.
	packedInc, err := PackDir(root, PackOptions{Includes: []string{".env.local"}})
	if err != nil {
		t.Fatalf("PackDir with explicit include: %v", err)
	}
	defer os.Remove(packedInc.ArchivePath)
	gotInc := listTarEntries(t, packedInc.ArchivePath)
	if !gotInc[".env.local"] || gotInc[".env"] {
		t.Fatalf("expected .env.local included and .env excluded, got %v", gotInc)
	}

	// P1-2: Parent directory --include MUST NEVER bypass explicit --exclude or default secret files inside it.
	mustWrite("src/app.go", "package src\n")
	mustWrite("src/.env", "TOP_SECRET=1\n")
	mustWrite("src/credentials.pem", "PRIVATE_KEY")
	mustWrite("docs/readme.md", "# docs\n")
	mustWrite("build/.env", "BUILD_SECRET=1\n")

	packedParentInc, err := PackDir(root, PackOptions{
		Includes: []string{"src", "build"},
		Excludes: []string{"src/.env"},
	})
	if err != nil {
		t.Fatalf("PackDir parent include + exclude: %v", err)
	}
	defer os.Remove(packedParentInc.ArchivePath)
	gotParent := listTarEntries(t, packedParentInc.ArchivePath)
	if !gotParent["src/app.go"] || !gotParent["build/out.bin"] {
		t.Fatalf("expected src/app.go and un-ignored build/out.bin included, got %v", gotParent)
	}
	for _, secret := range []string{"src/.env", "src/credentials.pem", "build/.env"} {
		if gotParent[secret] {
			t.Fatalf("parent --include leaked secret/excluded file %q! got=%v", secret, gotParent)
		}
	}

	// --only restricts upload strictly to selected subtree while still blocking secrets and --exclude.
	packedOnly, err := PackDir(root, PackOptions{
		Only:     []string{"src"},
		Excludes: []string{"src/app.go"},
	})
	if err != nil {
		t.Fatalf("PackDir --only: %v", err)
	}
	defer os.Remove(packedOnly.ArchivePath)
	gotOnly := listTarEntries(t, packedOnly.ArchivePath)
	if gotOnly["main.go"] || gotOnly["docs/readme.md"] || gotOnly["src/.env"] || gotOnly["src/credentials.pem"] || gotOnly["src/app.go"] {
		t.Fatalf("--only scope or exclude violated: got %v", gotOnly)
	}
}

func TestValidateArchiveSymlinkGraph(t *testing.T) {
	// Valid relative symlink within root
	if err := ValidateArchiveSymlinkGraph(
		map[string]struct{}{"workspace/a.txt": {}, "workspace/link.txt": {}},
		map[string]string{"workspace/link.txt": "a.txt"},
	); err != nil {
		t.Fatalf("expected valid symlink graph, got %v", err)
	}

	// Entry placed beneath a symlink ancestor must fail
	if err := ValidateArchiveSymlinkGraph(
		map[string]struct{}{"workspace/sub": {}, "workspace/sub/pwn.txt": {}},
		map[string]string{"workspace/sub": "other"},
	); err == nil {
		t.Fatal("expected entry beneath symlink ancestor to fail")
	}

	// Symlink chain escaping root must fail
	if err := ValidateArchiveSymlinkGraph(
		map[string]struct{}{"a/l1": {}, "l2": {}},
		map[string]string{"a/l1": "../l2", "l2": "../outside"},
	); err == nil {
		t.Fatal("expected escaping symlink chain to fail")
	}

	// Symlink cycle must fail
	if err := ValidateArchiveSymlinkGraph(
		map[string]struct{}{"a": {}, "b": {}},
		map[string]string{"a": "b", "b": "a"},
	); err == nil {
		t.Fatal("expected symlink cycle to fail")
	}
}

func TestVerifyAndExtractExportStrictChecks(t *testing.T) {
	tmp := t.TempDir()
	archivePath := filepath.Join(tmp, "export.tar.gz")
	content := []byte("report-line-1\n")
	sum := sha256.Sum256(content)
	contentSHA := hex.EncodeToString(sum[:])

	writeTestTarGz(t, archivePath, []tarSpec{
		{name: "outputs", kind: tar.TypeDir, mode: 0o755},
		{name: "outputs/report.txt", kind: tar.TypeReg, mode: 0o644, data: content},
	})

	manifest := apclient.SandboxExportManifest{
		ManifestVersion:   "v1",
		Complete:          true,
		Source:            "sandbox",
		SandboxID:         "sbx-1",
		PodUID:            "pod-1",
		UncompressedBytes: int64(len(content)),
		EntryCount:        2,
		Entries: []apclient.SandboxExportManifestEntry{
			{Path: "outputs", Kind: "directory", Size: 0, Mode: "0755"},
			{Path: "outputs/report.txt", Kind: "file", Size: int64(len(content)), Mode: "0644", SHA256: contentSHA},
		},
	}

	outDir := filepath.Join(tmp, "out")
	res, err := VerifyAndExtractExport(archivePath, manifest, ExtractOptions{OutDir: outDir})
	if err != nil {
		t.Fatalf("VerifyAndExtractExport valid: %v", err)
	}
	if res.ExtractedFiles != 1 || res.ExtractedDirs != 1 {
		t.Fatalf("unexpected extract counts: %+v", res)
	}
	got, err := os.ReadFile(filepath.Join(outDir, "outputs", "report.txt"))
	if err != nil || string(got) != string(content) {
		t.Fatalf("extracted file mismatch: got=%q err=%v", string(got), err)
	}

	// Re-extracting without --overwrite must fail with ErrLocalExists.
	_, err = VerifyAndExtractExport(archivePath, manifest, ExtractOptions{OutDir: outDir, Overwrite: false})
	if !errors.Is(err, apclient.ErrLocalExists) {
		t.Fatalf("expected ErrLocalExists on duplicate extract, got %v", err)
	}

	// Tampered manifest SHA must fail with ErrIntegrity and write ZERO files to a fresh outDir.
	badManifest := manifest
	badManifest.Entries = append([]apclient.SandboxExportManifestEntry(nil), manifest.Entries...)
	badManifest.Entries[1].SHA256 = strings.Repeat("0", 64)
	badOutDir := filepath.Join(tmp, "bad-out")
	_, err = VerifyAndExtractExport(archivePath, badManifest, ExtractOptions{OutDir: badOutDir})
	if !errors.Is(err, apclient.ErrIntegrity) {
		t.Fatalf("expected ErrIntegrity on sha mismatch, got %v", err)
	}
	if _, statErr := os.Stat(badOutDir); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("expected badOutDir not to be created on verification failure")
	}

	// Malicious traversal archive must fail before touching disk.
	evilPath := filepath.Join(tmp, "evil.tar.gz")
	writeTestTarGz(t, evilPath, []tarSpec{
		{name: "../escape.txt", kind: tar.TypeReg, mode: 0o644, data: []byte("boom")},
	})
	evilManifest := apclient.SandboxExportManifest{
		ManifestVersion:   "v1",
		Complete:          true,
		Source:            "sandbox",
		SandboxID:         "sbx-1",
		PodUID:            "pod-1",
		UncompressedBytes: 4,
		EntryCount:        1,
		Entries:           []apclient.SandboxExportManifestEntry{{Path: "../escape.txt", Kind: "file", Size: 4, Mode: "0644"}},
	}
	_, err = VerifyAndExtractExport(evilPath, evilManifest, ExtractOptions{OutDir: badOutDir})
	if !errors.Is(err, apclient.ErrIntegrity) {
		t.Fatalf("expected ErrIntegrity on path traversal, got %v", err)
	}
}

func TestVerifyAndExtractExportRejectsExistingLocalSymlinkBoundary(t *testing.T) {
	tmp := t.TempDir()
	outside := filepath.Join(tmp, "outside")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}

	archivePath := filepath.Join(tmp, "export.tar.gz")
	content := []byte("safe-payload\n")
	sum := sha256.Sum256(content)
	contentSHA := hex.EncodeToString(sum[:])
	writeTestTarGz(t, archivePath, []tarSpec{
		{name: "outputs", kind: tar.TypeDir, mode: 0o755},
		{name: "outputs/report.txt", kind: tar.TypeReg, mode: 0o644, data: content},
	})
	manifest := apclient.SandboxExportManifest{
		ManifestVersion:   "v1",
		Complete:          true,
		Source:            "sandbox",
		SandboxID:         "sbx-1",
		PodUID:            "pod-1",
		UncompressedBytes: int64(len(content)),
		EntryCount:        2,
		Entries: []apclient.SandboxExportManifestEntry{
			{Path: "outputs", Kind: "directory", Size: 0, Mode: "0755"},
			{Path: "outputs/report.txt", Kind: "file", Size: int64(len(content)), Mode: "0644", SHA256: contentSHA},
		},
	}

	outDir := filepath.Join(tmp, "out")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}
	linkPath := filepath.Join(outDir, "outputs")
	if err := os.Symlink(outside, linkPath); err != nil {
		t.Skipf("symlinks unavailable on this host without privileges: %v", err)
	}

	_, err := VerifyAndExtractExport(archivePath, manifest, ExtractOptions{OutDir: outDir, Overwrite: true})
	if !errors.Is(err, apclient.ErrIntegrity) {
		t.Fatalf("expected ErrIntegrity when local outDir contains symlink subdir, got %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(outside, "report.txt")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatal("export must never write through pre-existing local symlink outside outDir")
	}
}

func TestExportDefaultUncompressedLimitMatchesAP512MiB(t *testing.T) {
	if DefaultMaxExportUncompressedBytes != 512*1024*1024 {
		t.Fatalf("expected DefaultMaxExportUncompressedBytes=512MiB to match AP contract, got %d", DefaultMaxExportUncompressedBytes)
	}
	// Verify a >256 MiB high-compression archive (260 MiB zeros -> ~260 KiB gzip) passes ArchiveOnly verification.
	const bigSize int64 = 260 * 1024 * 1024
	tmp := t.TempDir()
	archivePath := filepath.Join(tmp, "big.tar.gz")
	f, err := os.Create(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	gw, _ := gzip.NewWriterLevel(f, gzip.BestSpeed)
	tw := tar.NewWriter(gw)
	if err := tw.WriteHeader(&tar.Header{
		Name:     "outputs/big.bin",
		Typeflag: tar.TypeReg,
		Mode:     0o644,
		Size:     bigSize,
	}); err != nil {
		t.Fatal(err)
	}
	chunk := make([]byte, 1024*1024)
	hasher := sha256.New()
	for written := int64(0); written < bigSize; written += int64(len(chunk)) {
		if _, err := tw.Write(chunk); err != nil {
			t.Fatal(err)
		}
		_, _ = hasher.Write(chunk)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gw.Close(); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()

	manifest := apclient.SandboxExportManifest{
		ManifestVersion:   "v1",
		Complete:          true,
		Source:            "sandbox",
		SandboxID:         "sbx-big",
		PodUID:            "pod-big",
		UncompressedBytes: bigSize,
		EntryCount:        1,
		Entries: []apclient.SandboxExportManifestEntry{
			{Path: "outputs/big.bin", Kind: "file", Size: bigSize, Mode: "0644", SHA256: hex.EncodeToString(hasher.Sum(nil))},
		},
	}

	res, err := VerifyAndExtractExport(archivePath, manifest, ExtractOptions{ArchiveOnly: true})
	if err != nil {
		t.Fatalf("expected 260 MiB high-compression export to pass 512 MiB bound, got %v", err)
	}
	if res.UncompressedBytes != bigSize {
		t.Fatalf("unexpected uncompressed bytes: %d", res.UncompressedBytes)
	}
}

type tarSpec struct {
	name string
	kind byte
	mode int64
	data []byte
	link string
}

func writeTestTarGz(t *testing.T, dst string, specs []tarSpec) {
	t.Helper()
	f, err := os.Create(dst)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gw := gzip.NewWriter(f)
	tw := tar.NewWriter(gw)
	for _, s := range specs {
		hdr := &tar.Header{
			Name:     s.name,
			Typeflag: s.kind,
			Mode:     s.mode,
			Size:     int64(len(s.data)),
			Linkname: s.link,
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if s.kind == tar.TypeReg && len(s.data) > 0 {
			if _, err := tw.Write(s.data); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gw.Close(); err != nil {
		t.Fatal(err)
	}
}

func listTarEntries(t *testing.T, archivePath string) map[string]bool {
	t.Helper()
	f, err := os.Open(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gr, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	defer gr.Close()
	tr := tar.NewReader(gr)
	out := map[string]bool{}
	for {
		hdr, err := tr.Next()
		if err != nil {
			break
		}
		out[strings.TrimSuffix(hdr.Name, "/")] = true
	}
	return out
}
