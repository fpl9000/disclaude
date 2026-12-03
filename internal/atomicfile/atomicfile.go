// Package atomicfile replaces a file's contents in one step, so that a crash
// or power cut during a write leaves either the old file or the new one,
// never a partial file.
package atomicfile

import (
	"fmt"
	"os"
	"path/filepath"
)

// WriteFile writes data to path atomically. It creates path's directory if
// needed (mode 0700), writes data to a temporary file in that directory,
// flushes it to disk, and renames it over path. The rename stays within one
// directory, and therefore one volume, so it is atomic; os.Rename replaces
// an existing file on Windows as well as on Unix. The new file has mode 0600
// (Windows ignores the mode; a per-user folder such as %AppData% is already
// private to its user).
func WriteFile(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("creating %s: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, filepath.Base(path)+".tmp-*")
	if err != nil {
		return fmt.Errorf("creating temporary file: %w", err)
	}
	tmpName := tmp.Name()
	// On any failure below, remove the temporary file.
	ok := false
	defer func() {
		if !ok {
			tmp.Close()
			os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		return fmt.Errorf("writing temporary file: %w", err)
	}
	// Flush to disk before the rename, so a power loss cannot leave the
	// renamed file empty.
	if err := tmp.Sync(); err != nil {
		return fmt.Errorf("flushing temporary file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("closing temporary file: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("replacing %s: %w", path, err)
	}
	ok = true
	return nil
}
