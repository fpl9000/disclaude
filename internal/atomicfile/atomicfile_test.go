package atomicfile

import (
	"os"
	"path/filepath"
	"testing"
)

// WriteFile creates the directory, replaces existing contents, and leaves
// no temporary files behind.
func TestWriteFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "f.txt")
	for _, want := range []string{"first", "second"} {
		if err := WriteFile(path, []byte(want)); err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(path)
		if err != nil || string(got) != want {
			t.Fatalf("read back %q, %v; want %q", got, err, want)
		}
	}
	entries, _ := os.ReadDir(filepath.Dir(path))
	if len(entries) != 1 {
		t.Fatalf("directory holds %d entries, want 1", len(entries))
	}
}
