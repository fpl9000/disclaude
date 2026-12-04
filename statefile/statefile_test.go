package statefile

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/fpl9000/disclaude/engine"
)

// A missing file is the first run: zero state, no error.
func TestLoadMissing(t *testing.T) {
	s := Store{Path: filepath.Join(t.TempDir(), "state.json")}
	st, err := s.Load()
	if err != nil || !reflect.DeepEqual(st, engine.State{}) {
		t.Fatalf("Load of missing file = %+v, %v; want zero state, nil", st, err)
	}
}

// What is saved is what is loaded, and the directory is created on demand.
func TestSaveLoadRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "state.json")
	s := Store{Path: path}
	want := engine.State{
		Budget:    engine.BudgetState{Day: "2026-12-02", Replies: 7, USD: 0.42},
		Paused:    true,
		Addresses: map[string]engine.AddressMark{"ch:general": {ID: "m9", Time: time.Date(2026, 12, 2, 14, 30, 0, 0, time.UTC)}},
	}
	if err := s.Save(want); err != nil {
		t.Fatal(err)
	}
	got, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	want.Version = engine.StateVersion
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("round trip: got %+v, want %+v", got, want)
	}
	// No temporary files are left behind.
	entries, _ := os.ReadDir(filepath.Dir(path))
	if len(entries) != 1 {
		t.Fatalf("directory holds %d entries, want only state.json", len(entries))
	}
}

// A corrupt file is an error and is left as it was.
func TestLoadCorrupt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := (Store{Path: path}).Load(); err == nil {
		t.Fatal("corrupt file loaded without error")
	}
	if data, _ := os.ReadFile(path); string(data) != "{not json" {
		t.Fatalf("corrupt file was changed to %q", data)
	}
}

// A file from a newer program version is refused.
func TestLoadNewerVersion(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	if err := os.WriteFile(path, []byte(`{"version": 99}`), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := (Store{Path: path}).Load()
	if err == nil || !strings.Contains(err.Error(), "newer") {
		t.Fatalf("newer version: err = %v", err)
	}
}
