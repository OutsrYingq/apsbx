package apclient

import (
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
)

// CommitTempFile atomically publishes tmpPath to dstPath.
// When overwrite is false, it uses atomic hard-link (falling back to O_CREATE|O_EXCL on filesystems
// without hard-link support) so concurrent writers can never silently clobber an existing file.
// On success, tmpPath is removed/consumed; on error, tmpPath is left intact for caller cleanup.
func CommitTempFile(tmpPath, dstPath string, overwrite bool, perm os.FileMode) error {
	if overwrite {
		if err := os.Rename(tmpPath, dstPath); err != nil {
			return fmt.Errorf("commit file %q: %w", dstPath, err)
		}
		return nil
	}

	if err := os.Link(tmpPath, dstPath); err == nil {
		_ = os.Remove(tmpPath)
		return nil
	} else if errors.Is(err, os.ErrExist) {
		return fmt.Errorf("%w: %s (pass --overwrite to replace)", ErrLocalExists, dstPath)
	}

	// Fallback for filesystems that do not support hard links: still atomic via O_CREATE|O_EXCL.
	if perm == 0 {
		perm = 0o644
	}
	dst, err := os.OpenFile(dstPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, perm)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return fmt.Errorf("%w: %s (pass --overwrite to replace)", ErrLocalExists, dstPath)
		}
		return fmt.Errorf("create destination %q: %w", dstPath, err)
	}
	src, openErr := os.Open(tmpPath)
	if openErr != nil {
		_ = dst.Close()
		_ = os.Remove(dstPath)
		return fmt.Errorf("reopen temp file: %w", openErr)
	}
	_, copyErr := io.Copy(dst, src)
	_ = src.Close()
	if copyErr != nil {
		_ = dst.Close()
		_ = os.Remove(dstPath)
		return fmt.Errorf("write destination %q: %w", dstPath, copyErr)
	}
	if runtime.GOOS != "windows" {
		_ = dst.Chmod(perm)
	}
	if err := dst.Sync(); err != nil {
		_ = dst.Close()
		_ = os.Remove(dstPath)
		return fmt.Errorf("sync destination %q: %w", dstPath, err)
	}
	if err := dst.Close(); err != nil {
		_ = os.Remove(dstPath)
		return fmt.Errorf("close destination %q: %w", dstPath, err)
	}
	_ = os.Remove(tmpPath)
	return nil
}
