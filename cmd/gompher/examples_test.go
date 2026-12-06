package main

import (
	"bytes"
	"os"
	"path/filepath"
	"sort"
	"testing"
)

// TestAllExamplesRunWithRace transpiles, builds, and executes every example
// package under ../../examples with -race via the CLI overlay pipeline.
func TestAllExamplesRunWithRace(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping full examples -race sweep in -short mode")
	}

	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve repo root: %v", err)
	}
	examplesDir := filepath.Join(root, "examples")
	entries, err := os.ReadDir(examplesDir)
	if err != nil {
		t.Fatalf("read examples dir: %v", err)
	}

	var dirs []string
	for _, e := range entries {
		if e.IsDir() {
			dirs = append(dirs, e.Name())
		}
	}
	sort.Strings(dirs)
	if len(dirs) == 0 {
		t.Fatal("no example directories found")
	}

	origWD, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	if err := os.Chdir(root); err != nil {
		t.Fatalf("chdir repo root: %v", err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWD) })

	for _, name := range dirs {
		t.Run(name, func(t *testing.T) {
			pkg := "./examples/" + name
			var stdout, stderr bytes.Buffer
			code := run([]string{"run", "-race", pkg}, nil, &stdout, &stderr)
			if code != 0 {
				t.Fatalf("gompher run -race %s exited with %d\nstdout:\n%s\nstderr:\n%s",
					pkg, code, stdout.String(), stderr.String())
			}
		})
	}
}
