package scan

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDirWithIgnore(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{
		"a.txt":        "a",
		"b.log":        "b",
		"skipme/x.txt": "x",
		"keep/c.txt":   "c",
		"keep/d.log":   "d",
	}
	for rel, content := range files {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	ignore := func(rel string, isDir bool) bool {
		return strings.HasSuffix(rel, ".log") || (isDir && rel == "skipme")
	}
	got, err := DirWithIgnore(root, ignore)
	if err != nil {
		t.Fatal(err)
	}

	for _, want := range []string{"a.txt", "keep", "keep/c.txt"} {
		if _, ok := got[want]; !ok {
			t.Errorf("falta %q en el inventario", want)
		}
	}
	if len(got) != 3 {
		t.Errorf("hay %d entradas, quería 3: %v", len(got), got)
	}
}
