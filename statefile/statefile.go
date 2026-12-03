// Package statefile stores the disclaude engine's State in a small JSON file.
//
// The file is replaced atomically on every save: the new contents are
// written to a temporary file in the same directory, flushed to disk, and
// then renamed over the old file. os.Rename replaces an existing file on
// Windows as well as on Unix, so a crash leaves either the old file or the
// new one, never a half-written one.
package statefile

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/fpl9000/disclaude/engine"
)

// Store implements engine.StateStore on top of one JSON file.
type Store struct {
	// Path is the state file, for example
	// C:\Users\fran\AppData\Roaming\disclaude\state.json. Its directory is
	// created on the first save if it does not exist.
	Path string
}

// Load reads the state file. A missing file is not an error: it means the
// bot has never saved state, and the zero State is returned. A file that
// cannot be parsed, or that a newer version of the program wrote, is an
// error and is left untouched; the engine then starts paused and writes
// nothing until the owner resumes it.
func (s Store) Load() (engine.State, error) {
	var st engine.State
	data, err := os.ReadFile(s.Path)
	if errors.Is(err, fs.ErrNotExist) {
		return engine.State{}, nil
	}
	if err != nil {
		return engine.State{}, fmt.Errorf("reading state file: %w", err)
	}
	if err := json.Unmarshal(data, &st); err != nil {
		return engine.State{}, fmt.Errorf("state file is not valid JSON: %w", err)
	}
	if st.Version > engine.StateVersion {
		return engine.State{}, fmt.Errorf("state file has version %d, newer than this program understands (%d)", st.Version, engine.StateVersion)
	}
	return st, nil
}

// Save writes st atomically, setting its Version to engine.StateVersion.
func (s Store) Save(st engine.State) error {
	st.Version = engine.StateVersion
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return fmt.Errorf("encoding state: %w", err)
	}
	data = append(data, '\n')

	dir := filepath.Dir(s.Path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("creating state directory: %w", err)
	}
	// The temporary file must be in the same directory so the rename stays
	// on one volume and is atomic.
	tmp, err := os.CreateTemp(dir, filepath.Base(s.Path)+".tmp-*")
	if err != nil {
		return fmt.Errorf("creating temporary state file: %w", err)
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
		return fmt.Errorf("writing temporary state file: %w", err)
	}
	// Flush to disk before the rename, so a power loss cannot leave the
	// renamed file empty.
	if err := tmp.Sync(); err != nil {
		return fmt.Errorf("flushing temporary state file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("closing temporary state file: %w", err)
	}
	if err := os.Rename(tmpName, s.Path); err != nil {
		return fmt.Errorf("replacing state file: %w", err)
	}
	ok = true
	return nil
}
