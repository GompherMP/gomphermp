package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestRemapWriterReplacesSplitPaths(t *testing.T) {
	var out bytes.Buffer
	w := newRemapWriter(&out, []overlayEntry{{
		Original:  "/home/u/project/main.go",
		Generated: "/tmp/gompher-overlay-123/0001_main.go",
	}}, "/home/u/project")

	// The path arrives split across two writes, as happens with a streamed
	// compiler diagnostic.
	if _, err := w.Write([]byte("/tmp/gompher-over")); err != nil {
		t.Fatalf("write: %v", err)
	}
	if _, err := w.Write([]byte("lay-123/0001_main.go:42:10: type mismatch\n")); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := w.Flush(); err != nil {
		t.Fatalf("flush: %v", err)
	}

	got := out.String()
	if strings.Contains(got, "gompher-overlay") {
		t.Fatalf("temp path survived: %q", got)
	}
	if !strings.Contains(got, "/home/u/project/main.go:42:10: type mismatch") {
		t.Fatalf("original path missing: %q", got)
	}
}

func TestRemapWriterRelativePath(t *testing.T) {
	var out bytes.Buffer
	w := newRemapWriter(&out, []overlayEntry{{
		Original:  "/home/u/project/main.go",
		Generated: "/home/u/project/tmp/0001_main.go",
	}}, "/home/u/project")

	w.Write([]byte("tmp/0001_main.go:7:2: boom\n"))
	w.Flush()

	if got := out.String(); got != "/home/u/project/main.go:7:2: boom\n" {
		t.Fatalf("got %q", got)
	}
}

func TestRemapWriterPassesCleanOutputThrough(t *testing.T) {
	var out bytes.Buffer
	w := newRemapWriter(&out, nil, "")
	w.Write([]byte("ok  \texample.com/pkg\t0.01s\n"))
	w.Flush()
	if got := out.String(); got != "ok  \texample.com/pkg\t0.01s\n" {
		t.Fatalf("got %q", got)
	}
}

func TestCheckMultiFilePackage(t *testing.T) {
	// The shared variable lives in a sibling file; only package-wide analysis
	// resolves it as an outer variable.
	prog := newProgram(t, map[string]string{
		"pkg/vars.go": `package pkg

var Total int
`,
		"pkg/loop.go": `package pkg

func Run() {
	//gompher parallel for
	for i := 0; i < 4; i++ {
		Total += i
	}
}
`,
	})

	r := runIn(t, prog.dir, "", "check", "./pkg")
	if r.code != 0 {
		t.Fatalf("check exited %d, want 0\nstderr:\n%s", r.code, r.stderr)
	}
	if !strings.Contains(r.stderr, "GOMPHER101") {
		t.Fatalf("check missed the cross-file shared write:\n%s", r.stderr)
	}
	if !strings.Contains(r.stderr, "loop.go:") {
		t.Fatalf("diagnostic points at the wrong file:\n%s", r.stderr)
	}
}
