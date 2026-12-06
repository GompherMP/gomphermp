package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/token"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/gomphermp/gomphermp/internal/parser"
	"github.com/gomphermp/gomphermp/internal/printer"
	"github.com/gomphermp/gomphermp/internal/transformer"
)

// goPos is one positional command-line argument that is forwarded to the Go
// toolchain. local is the absolute local path (empty for import paths that are
// not on disk). pattern marks a recursive "dir/..." argument.
type goPos struct {
	arg     string
	local   string
	pattern bool
}

// discovery is everything the overlay pipeline needs to know about the
// positional arguments: how to forward them, which package directories must be
// transpiled, and whether a single .go file was named (which controls the
// legacy default output name).
type discovery struct {
	positions    []goPos
	packages     []string
	singleGoFile string
}

// anchor returns the first absolute local target, used to pick the module
// whose go.mod the go command should run against.
func (d *discovery) anchor() string {
	for _, p := range d.positions {
		if p.local != "" {
			return p.local
		}
	}
	return ""
}

// discover classifies the positional arguments and collects the package
// directories that need transpiling. Import paths that do not exist on disk are
// forwarded to the Go command untouched.
func discover(positionals []string, cwd string) (*discovery, error) {
	d := &discovery{}
	seen := make(map[string]bool)

	addPackage := func(dir string) {
		dir = filepath.Clean(dir)
		if !seen[dir] {
			seen[dir] = true
			d.packages = append(d.packages, dir)
		}
	}

	fileTargets := 0
	var single string
	var dirTargets, patternTargets int

	for _, p := range positionals {
		abs := p
		if !filepath.IsAbs(abs) {
			abs = filepath.Join(cwd, p)
		}

		if strings.HasSuffix(p, "...") {
			root := strings.TrimSuffix(p, "...")
			root = strings.TrimRight(root, `/\`)
			if root == "" {
				root = "."
			}
			absRoot := root
			if !filepath.IsAbs(absRoot) {
				absRoot = filepath.Join(cwd, root)
			}
			st, err := os.Stat(absRoot)
			if err != nil {
				return nil, fmt.Errorf("cannot access %s: %v", root, err)
			}
			if !st.IsDir() {
				return nil, fmt.Errorf("%s is not a directory", root)
			}
			dirs, err := walkPackages(absRoot)
			if err != nil {
				return nil, fmt.Errorf("walk %s: %v", root, err)
			}
			for _, dir := range dirs {
				addPackage(dir)
			}
			d.positions = append(d.positions, goPos{arg: p, local: absRoot, pattern: true})
			patternTargets++
			continue
		}

		if strings.HasSuffix(p, ".go") {
			st, err := os.Stat(abs)
			if err != nil {
				return nil, fmt.Errorf("cannot access %s: %v", p, err)
			}
			if st.IsDir() {
				return nil, fmt.Errorf("%s is a directory, not a .go file", p)
			}
			addPackage(filepath.Dir(abs))
			d.positions = append(d.positions, goPos{arg: p, local: abs})
			fileTargets++
			single = abs
			continue
		}

		st, err := os.Stat(abs)
		if err == nil && st.IsDir() {
			addPackage(abs)
			d.positions = append(d.positions, goPos{arg: p, local: abs})
			dirTargets++
			continue
		}
		if err == nil {
			return nil, fmt.Errorf("%s is not a .go file or a directory", p)
		}

		// Not on disk: an import path or module pattern. The go command knows
		// how to resolve it, so pass it through untouched.
		d.positions = append(d.positions, goPos{arg: p})
	}

	if len(positionals) == 1 && fileTargets == 1 && dirTargets == 0 && patternTargets == 0 {
		d.singleGoFile = single
	}

	sort.Strings(d.packages)
	return d, nil
}

// walkPackages returns every directory at or below root that directly contains
// at least one .go file. Hidden directories, VCS data, vendored code and
// testdata are skipped, matching how the go tool treats them.
func walkPackages(root string) ([]string, error) {
	var dirs []string

	var walk func(string) error
	walk = func(dir string) error {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return err
		}

		hasGo := false
		for _, e := range entries {
			if !e.IsDir() && strings.HasSuffix(e.Name(), ".go") {
				hasGo = true
				break
			}
		}
		if hasGo {
			dirs = append(dirs, dir)
		}

		for _, e := range entries {
			if !e.IsDir() || skipDir(e.Name()) {
				continue
			}
			if err := walk(filepath.Join(dir, e.Name())); err != nil {
				return err
			}
		}
		return nil
	}

	if err := walk(root); err != nil {
		return nil, err
	}
	sort.Strings(dirs)
	return dirs, nil
}

// skipDir reports whether a recursive walk must ignore a directory name.
func skipDir(name string) bool {
	switch name {
	case ".git", "vendor", "testdata", "node_modules":
		return true
	}
	return strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_")
}

// packageFiles lists the .go files of one package directory in deterministic
// order. Test files are included only when includeTests is set.
func packageFiles(dir string, includeTests bool) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}

	var files []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if !strings.HasSuffix(name, ".go") {
			continue
		}
		if !includeTests && strings.HasSuffix(name, "_test.go") {
			continue
		}
		files = append(files, filepath.Join(dir, name))
	}
	sort.Strings(files)
	return files, nil
}

// generatedFile is one rewritten file: where it came from and its transformed
// AST (ready to be formatted).
type generatedFile struct {
	original string
	result   *parser.ParseResult
}

// parsedUnit pairs a source path with its ParseResult so package grouping can
// print each file back to the right original path.
type parsedUnit struct {
	path   string
	result *parser.ParseResult
}

// transpileFiles parses files with one shared token.FileSet, groups them by
// declared package (so a test file with an external "_test" package is never
// mixed into the production package), and rewrites every group that contains at
// least one //gompher directive.
func transpileFiles(files []string) ([]*generatedFile, int, error) {
	hasDirective := false
	for _, path := range files {
		src, err := os.ReadFile(path)
		if err != nil {
			return nil, 0, fmt.Errorf("cannot read %s: %v", path, err)
		}
		if bytes.Contains(src, []byte("//gompher")) {
			hasDirective = true
		}
	}
	if !hasDirective {
		return nil, 0, nil
	}

	fset := token.NewFileSet()
	groups := make(map[string][]parsedUnit)
	var order []string

	for _, path := range files {
		result, err := parser.ParseFile(fset, path, nil)
		if err != nil {
			return nil, 0, err
		}
		name := result.File.Name.Name
		if _, ok := groups[name]; !ok {
			order = append(order, name)
		}
		groups[name] = append(groups[name], parsedUnit{path: path, result: result})
	}

	var out []*generatedFile
	directives := 0

	for _, name := range order {
		units := groups[name]

		groupHasDirective := false
		for _, u := range units {
			if len(u.result.Nodes) > 0 {
				groupHasDirective = true
				break
			}
		}
		if !groupHasDirective {
			continue
		}

		results := make([]*parser.ParseResult, len(units))
		for i, u := range units {
			results[i] = u.result
		}
		if err := transformer.TransformPackage(results); err != nil {
			return nil, 0, err
		}

		for _, u := range units {
			if len(u.result.Nodes) == 0 {
				continue
			}
			directives += len(u.result.Nodes)
			out = append(out, &generatedFile{original: u.path, result: u.result})
		}
	}

	return out, directives, nil
}

// overlayEntry maps one original source file to its generated counterpart.
type overlayEntry struct {
	Original  string
	Generated string
}

// overlayConfig is the JSON document understood by `go build -overlay`.
type overlayConfig struct {
	Replace map[string]string
}

// writeOverlay renders entries into overlay.json inside tmpDir and returns its
// absolute path.
func writeOverlay(tmpDir string, entries []overlayEntry) (string, error) {
	cfg := overlayConfig{Replace: make(map[string]string, len(entries))}
	for _, e := range entries {
		cfg.Replace[e.Original] = e.Generated
	}

	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return "", fmt.Errorf("marshal overlay: %v", err)
	}
	data = append(data, '\n')

	path := filepath.Join(tmpDir, "overlay.json")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return "", fmt.Errorf("write overlay: %v", err)
	}
	return path, nil
}

// buildOverlay transpiles every package that contains a //gompher directive and
// writes each rewritten file into tmpDir. Nothing is ever written inside the
// user's source tree.
func buildOverlay(packages []string, tmpDir string, includeTests bool, log *logger) ([]overlayEntry, int, error) {
	var entries []overlayEntry
	directives := 0
	seq := 0

	for _, dir := range packages {
		files, err := packageFiles(dir, includeTests)
		if err != nil {
			return nil, 0, fmt.Errorf("read package %s: %v", dir, err)
		}
		if len(files) == 0 {
			continue
		}

		generated, count, err := transpileFiles(files)
		if err != nil {
			return nil, 0, fmt.Errorf("transpile %s: %w", dir, err)
		}
		if len(generated) == 0 {
			log.printf("skip %s (no //gompher directives)\n", dir)
			continue
		}

		for _, g := range generated {
			seq++
			outPath := filepath.Join(tmpDir, fmt.Sprintf("%04d_%s", seq, filepath.Base(g.original)))
			if err := printer.Print(g.result, outPath); err != nil {
				return nil, 0, fmt.Errorf("write %s: %v", outPath, err)
			}
			entries = append(entries, overlayEntry{Original: g.original, Generated: outPath})
			log.printf("transpiled %s -> %s\n", g.original, outPath)
		}
		directives += count
	}

	return entries, directives, nil
}

// findModuleRoot walks up from start until it finds a go.mod.
func findModuleRoot(start string) string {
	dir := start
	if info, err := os.Stat(dir); err == nil && !info.IsDir() {
		dir = filepath.Dir(dir)
	}
	for {
		if info, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil && !info.IsDir() {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}

// writeTranspiled formats result and writes it to path, creating parent
// directories as needed.
func writeTranspiled(result *parser.ParseResult, path string) error {
	src, err := printer.Format(result)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("create %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, src, 0o644); err != nil {
		return fmt.Errorf("write %s: %v", path, err)
	}
	return nil
}

// logger writes optional pipeline detail to stderr.
type logger struct {
	w      io.Writer
	on     bool
	prefix string
}

func (l *logger) printf(format string, args ...any) {
	if l == nil || !l.on {
		return
	}
	msg := fmt.Sprintf(format, args...)
	fmt.Fprint(l.w, l.prefix, ": ", msg)
}

// remapWriter rewrites temporary overlay paths to the original source paths
// before forwarding compiler output to the real stderr.
type remapWriter struct {
	w       io.Writer
	replace []pathReplacement
	buf     []byte
}

// pathReplacement is one generated -> original path mapping.
type pathReplacement struct {
	generated string
	original  string
}

// newRemapWriter builds a writer that replaces each generated overlay path in
// the stream with its original source path. The go command may print either the
// absolute generated path or one relative to the directory it ran in, so both
// spellings are registered. Longer generated paths are matched first so a
// generated file that is a prefix of another cannot shadow it.
func newRemapWriter(w io.Writer, entries []overlayEntry, cmdDir string) *remapWriter {
	replacements := make([]pathReplacement, 0, 2*len(entries))
	seen := make(map[string]bool)
	add := func(generated, original string) {
		if generated == "" || original == "" || generated == original || seen[generated] {
			return
		}
		seen[generated] = true
		replacements = append(replacements, pathReplacement{generated: generated, original: original})
	}

	for _, e := range entries {
		add(e.Generated, e.Original)
		if cmdDir != "" && filepath.IsAbs(e.Generated) {
			if rel, err := filepath.Rel(cmdDir, e.Generated); err == nil && rel != "." {
				add(rel, e.Original)
			}
		}
	}
	sort.Slice(replacements, func(i, j int) bool {
		return len(replacements[i].generated) > len(replacements[j].generated)
	})
	return &remapWriter{w: w, replace: replacements}
}

// Write buffers a partial final line so a path split across two Write calls is
// still remapped, then forwards every complete line.
func (r *remapWriter) Write(p []byte) (int, error) {
	r.buf = append(r.buf, p...)
	for {
		idx := bytes.IndexByte(r.buf, '\n')
		if idx < 0 {
			break
		}
		line := r.buf[:idx+1]
		if err := r.writeLine(line); err != nil {
			return 0, err
		}
		r.buf = r.buf[idx+1:]
	}
	return len(p), nil
}

// Flush forwards any buffered trailing partial line.
func (r *remapWriter) Flush() error {
	if len(r.buf) == 0 {
		return nil
	}
	line := r.buf
	r.buf = nil
	return r.writeLine(line)
}

func (r *remapWriter) writeLine(line []byte) error {
	out := line
	for _, rep := range r.replace {
		out = bytes.ReplaceAll(out, []byte(rep.generated), []byte(rep.original))
	}
	if _, err := r.w.Write(out); err != nil {
		return err
	}
	return nil
}
