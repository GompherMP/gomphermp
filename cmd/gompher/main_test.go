package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// repoRoot returns the module root so fixtures can import the local runtime
// package through a synthetic module.
func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatalf("go.mod not found above %s", dir)
		}
		dir = parent
	}
}

// program is a synthetic module used as a build target. It lives outside the
// repository under t.TempDir(), so tests also exercise cross-module resolution.
type program struct {
	dir string // module root
}

// newProgram creates a temp module that replaces the gomphermp import with the
// real repository, then writes files relative to the module root.
func newProgram(t *testing.T, files map[string]string) *program {
	t.Helper()

	dir, err := os.MkdirTemp(t.TempDir(), "prog-*")
	if err != nil {
		t.Fatalf("mkdtemp: %v", err)
	}

	gomod := fmt.Sprintf(`module example.com/fixture

go 1.22.2

require github.com/gomphermp/gomphermp v0.0.0

replace github.com/gomphermp/gomphermp => %s
`, repoRoot(t))

	writeFiles(t, dir, map[string]string{"go.mod": gomod})
	if len(files) > 0 {
		writeFiles(t, dir, files)
	}
	return &program{dir: dir}
}

// write writes one file below the module root.
func (p *program) write(t *testing.T, name, content string) {
	t.Helper()
	writeFiles(t, p.dir, map[string]string{name: content})
}

// writeFiles creates files below root, making parent directories as needed.
func writeFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatalf("write %s: %v", path, err)
		}
	}
}

// snapshot records every file below dir with its contents, so tests can prove a
// command never modified (or added to) the source tree.
func snapshot(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := make(map[string]string)

	err := filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		out[rel] = string(data)
		return nil
	})
	if err != nil {
		t.Fatalf("snapshot %s: %v", dir, err)
	}
	return out
}

// assertTreeUnchanged fails if the current tree differs from before in any way,
// which catches leftover gompher_*.go files as well as modified sources.
func assertTreeUnchanged(t *testing.T, dir string, before map[string]string) {
	t.Helper()
	after := snapshot(t, dir)

	for name, content := range before {
		if got, ok := after[name]; !ok {
			t.Errorf("%s disappeared", name)
		} else if got != content {
			t.Errorf("%s was modified", name)
		}
	}
	for name := range after {
		if _, ok := before[name]; !ok {
			t.Errorf("unexpected file left behind: %s", name)
		}
	}
}

// result is the captured outcome of one run invocation.
type result struct {
	code   int
	stdout string
	stderr string
}

// runIn executes the CLI's run with dir as the process working directory. It
// restores the old cwd when done.
func runIn(t *testing.T, dir string, stdin string, args ...string) result {
	t.Helper()

	old, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatalf("chdir %s: %v", dir, err)
	}
	defer func() {
		if err := os.Chdir(old); err != nil {
			t.Fatalf("restore cwd: %v", err)
		}
	}()

	var stdout, stderr bytes.Buffer
	code := run(args, strings.NewReader(stdin), &stdout, &stderr)
	return result{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

// mustRun runs the CLI and fails on a non-zero exit code.
func mustRun(t *testing.T, dir string, args ...string) result {
	t.Helper()
	r := runIn(t, dir, "", args...)
	if r.code != 0 {
		t.Fatalf("gompher %s exited %d\nstdout:\n%s\nstderr:\n%s",
			strings.Join(args, " "), r.code, r.stdout, r.stderr)
	}
	return r
}

// runBinary executes a compiled binary and returns its trimmed stdout.
func runBinary(t *testing.T, path string, args ...string) string {
	t.Helper()
	out, err := exec.Command(path, args...).CombinedOutput()
	if err != nil {
		t.Fatalf("run %s: %v\n%s", path, err, out)
	}
	return strings.TrimSpace(string(out))
}

// withDirectives is a single-file program whose deterministic output proves the
// directive was rewritten (the runtime path only exists in generated code).
func withDirectives() string {
	return `package main

import "fmt"

func main() {
	total := 0
	//gompher parallel for reduction(+:total)
	for i := 1; i <= 4; i++ {
		total += i
	}
	fmt.Println("total", total)
}
`
}

// directiveOutput is the deterministic stdout of the if-withDirectives program.
const directiveOutput = "total 10"

func TestVersionAndHelp(t *testing.T) {

	for _, args := range [][]string{{"--version"}, {"-v"}, {"version"}} {
		r := mustRun(t, t.TempDir(), args...)
		if !strings.Contains(r.stdout, "gompher version") {
			t.Errorf("gompher %v: want version line, got %q", args, r.stdout)
		}
	}

	for _, args := range [][]string{{"--help"}, {"-h"}, {"help"}} {
		r := mustRun(t, t.TempDir(), args...)
		for _, sub := range []string{"build", "run", "test", "transpile", "-overlay", "--keep-temp"} {
			if !strings.Contains(r.stdout, sub) {
				t.Errorf("gompher %v: help text misses %q", args, sub)
			}
		}
	}

	for _, sub := range []string{"build", "run", "test", "transpile"} {
		r := mustRun(t, t.TempDir(), sub, "--help")
		if !strings.Contains(r.stdout, sub) {
			t.Errorf("gompher %s --help: missing subcommand name", sub)
		}
	}
}

func TestBuildSingleFileWithDirectives(t *testing.T) {

	prog := newProgram(t, map[string]string{"main.go": withDirectives()})
	before := snapshot(t, prog.dir)

	bin := filepath.Join(t.TempDir(), "hello")
	mustRun(t, prog.dir, "build", "-o", bin, "main.go")

	if got, want := runBinary(t, bin), directiveOutput; got != want {
		t.Fatalf("output mismatch\ngot:\n%s\nwant:\n%s", got, want)
	}
	assertTreeUnchanged(t, prog.dir, before)
}

func TestBuildDefaultOutputName(t *testing.T) {

	prog := newProgram(t, map[string]string{"hello.go": withDirectives()})
	before := snapshot(t, prog.dir)

	mustRun(t, prog.dir, "build", "hello.go")

	name := "hello"
	if got := runBinary(t, filepath.Join(prog.dir, name)); got != directiveOutput {
		t.Fatalf("default binary output = %q", got)
	}

	// The binary is the only expected new file; no generated sources remain.
	after := snapshot(t, prog.dir)
	if _, ok := after[name]; !ok {
		t.Fatalf("expected default binary %q", name)
	}
	for file := range after {
		if file != name {
			if _, existed := before[file]; !existed {
				t.Errorf("unexpected file left behind: %s", file)
			}
		}
	}
}

func TestBuildRaceMultiFilePackage(t *testing.T) {

	// main.go uses the Greeter type and the defaultName variable declared in
	// helper.go from inside a //gompher directive. This only compiles when both
	// files are transpiled together (TransformPackage) and the overlay replaces
	// both.
	prog := newProgram(t, map[string]string{
		"pkg/helper.go": `package main

type Greeter struct{ Name string }

func (g Greeter) Hello() string { return "hello " + g.Name }

var defaultName = "gompher"
`,
		"pkg/main.go": `package main

import "fmt"

func main() {
	//gompher parallel
	{
		g := Greeter{Name: defaultName}
		fmt.Println(g.Hello())
	}
}
`,
	})
	before := snapshot(t, prog.dir)

	bin := filepath.Join(t.TempDir(), "multifile")
	mustRun(t, prog.dir, "build", "-race", "-o", bin, "./pkg")

	out := runBinary(t, bin)
	if out == "" {
		t.Fatal("empty output")
	}
	for _, line := range strings.Split(out, "\n") {
		if line != "hello gompher" {
			t.Errorf("unexpected line %q in output:\n%s", line, out)
		}
	}
	assertTreeUnchanged(t, prog.dir, before)
}

func TestBuildGoFlagsBeforeAndAfterTargets(t *testing.T) {

	prog := newProgram(t, map[string]string{"main.go": withDirectives()})
	before := snapshot(t, prog.dir)

	bin := filepath.Join(t.TempDir(), "flags")
	mustRun(t, prog.dir, "build", "./main.go", "-race", "-o", bin)
	if got := runBinary(t, bin); got != directiveOutput {
		t.Fatalf("output = %q", got)
	}

	bin2 := filepath.Join(t.TempDir(), "flags2")
	mustRun(t, prog.dir, "build", "-race", "-o", bin2, "./main.go")
	if got := runBinary(t, bin2); got != directiveOutput {
		t.Fatalf("output = %q", got)
	}
	assertTreeUnchanged(t, prog.dir, before)
}

func TestRunWithProgramArguments(t *testing.T) {

	src := `package main

import (
	"fmt"
	"os"
)

func main() {
	//gompher parallel
	{
		fmt.Println("args:", os.Args[1:])
	}
}
`
	prog := newProgram(t, map[string]string{"main.go": src})
	before := snapshot(t, prog.dir)

	r := mustRun(t, prog.dir, "run", "main.go", "--", "one", "two")
	if !strings.Contains(r.stdout, "args: [one two]") {
		t.Fatalf("run -- args: got %q", r.stdout)
	}

	// go run also accepts trailing arguments without an explicit separator.
	r = mustRun(t, prog.dir, "run", "main.go", "alpha", "beta")
	if !strings.Contains(r.stdout, "args: [alpha beta]") {
		t.Fatalf("run trailing args: got %q", r.stdout)
	}

	// Flags after the target belong to the program.
	r = mustRun(t, prog.dir, "run", "main.go", "-x")
	if !strings.Contains(r.stdout, "args: [-x]") {
		t.Fatalf("run flag-like arg: got %q", r.stdout)
	}

	assertTreeUnchanged(t, prog.dir, before)
}

func TestRunRaceForwarding(t *testing.T) {

	prog := newProgram(t, map[string]string{"main.go": withDirectives()})
	before := snapshot(t, prog.dir)

	r := mustRun(t, prog.dir, "run", "-race", "./main.go")
	if !strings.Contains(r.stdout, directiveOutput) {
		t.Fatalf("run -race output = %q", r.stdout)
	}
	assertTreeUnchanged(t, prog.dir, before)
}

func TestTestRaceWithDirectives(t *testing.T) {

	// Production code and test code both carry directives; the test calls into
	// the transformed production function.
	prog := newProgram(t, map[string]string{
		"pkg/prod.go": `package pkg

func Sum(n int) int {
	total := 0
	//gompher parallel for reduction(+:total)
	for i := 0; i < n; i++ {
		total += i
	}
	return total
}
`,
		"pkg/prod_test.go": `package pkg

import "testing"

func TestSum(t *testing.T) {
	if got := Sum(5); got != 10 {
		t.Fatalf("Sum(5) = %d", got)
	}
}
`,
	})
	before := snapshot(t, prog.dir)

	r := mustRun(t, prog.dir, "test", "-race", "./pkg")
	if !strings.Contains(r.stdout, "ok") && !strings.Contains(r.stderr, "ok") {
		t.Fatalf("go test did not report ok\nstdout:\n%s\nstderr:\n%s", r.stdout, r.stderr)
	}
	assertTreeUnchanged(t, prog.dir, before)
}

func TestTestDirectivesInTestFiles(t *testing.T) {

	prog := newProgram(t, map[string]string{
		"pkg/prod.go": `package pkg

func Double(n int) int { return 2 * n }
`,
		"pkg/prod_test.go": `package pkg

import (
	"fmt"
	"testing"
)

func TestParallel(t *testing.T) {
	//gompher parallel for
	for i := 0; i < 3; i++ {
		fmt.Println("check", i, Double(i))
	}
}
`,
	})
	before := snapshot(t, prog.dir)

	r := mustRun(t, prog.dir, "test", "-race", "./pkg")
	if !strings.Contains(r.stdout, "ok") && !strings.Contains(r.stderr, "ok") {
		t.Fatalf("go test did not pass\nstdout:\n%s\nstderr:\n%s", r.stdout, r.stderr)
	}
	assertTreeUnchanged(t, prog.dir, before)
}

func TestTestRecursivePattern(t *testing.T) {

	prog := newProgram(t, map[string]string{
		"a/a.go": `package a

func Add(x, y int) int { return x + y }
`,
		"a/a_test.go": `package a

import "testing"

func TestAdd(t *testing.T) {
	//gompher parallel
	{
		if Add(1, 2) != 3 {
			t.Fatal("bad")
		}
	}
}
`,
		"b/b.go": `package b

func Neg(x int) int { return -x }
`,
	})
	before := snapshot(t, prog.dir)

	r := mustRun(t, prog.dir, "test", "./...")
	if !strings.Contains(r.stdout, "ok") && !strings.Contains(r.stderr, "ok") {
		t.Fatalf("recursive test failed\nstdout:\n%s\nstderr:\n%s", r.stdout, r.stderr)
	}
	assertTreeUnchanged(t, prog.dir, before)
}

func TestTestExternalTestPackage(t *testing.T) {
	prog := newProgram(t, map[string]string{
		"pkg/prod.go": `package pkg

func Sum(n int) int {
	total := 0
	//gompher parallel for reduction(+:total)
	for i := 0; i < n; i++ {
		total += i
	}
	return total
}
`,
		// An external test package must be transpiled as its own package, never
		// mixed into the production package.
		"pkg/external_test.go": `package pkg_test

import (
	"testing"

	"example.com/fixture/pkg"
)

func TestExternal(t *testing.T) {
	//gompher parallel
	{
		if pkg.Sum(5) != 10 {
			t.Fatal("bad sum")
		}
	}
}
`,
	})
	before := snapshot(t, prog.dir)

	r := mustRun(t, prog.dir, "test", "-race", "./pkg")
	if !strings.Contains(r.stdout, "ok") && !strings.Contains(r.stderr, "ok") {
		t.Fatalf("external test package failed\nstdout:\n%s\nstderr:\n%s", r.stdout, r.stderr)
	}
	assertTreeUnchanged(t, prog.dir, before)
}

func TestTranspilePrintsSourceToStdout(t *testing.T) {

	prog := newProgram(t, map[string]string{"main.go": withDirectives()})
	before := snapshot(t, prog.dir)

	r := mustRun(t, prog.dir, "transpile", "main.go")
	if !strings.Contains(r.stdout, "package main") {
		t.Fatalf("transpile stdout does not look like Go source:\n%s", r.stdout)
	}
	if strings.Contains(r.stdout, "//gompher") {
		t.Fatalf("transpile left directives in the output:\n%s", r.stdout)
	}
	if !strings.Contains(r.stdout, "Code generated by GompherMP") {
		t.Fatalf("transpile output misses the generated header:\n%s", r.stdout)
	}

	// The emitted source must itself be valid, directive-free Go.
	outFile := filepath.Join(t.TempDir(), "out.go")
	if err := os.WriteFile(outFile, []byte(r.stdout), 0o644); err != nil {
		t.Fatalf("write output: %v", err)
	}
	cmd := exec.Command("gofmt", "-l", outFile)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("gofmt failed: %v\n%s", err, out)
	} else if len(bytes.TrimSpace(out)) != 0 {
		t.Fatalf("transpiled source is not gofmt-clean: %s", out)
	}

	assertTreeUnchanged(t, prog.dir, before)
}

func TestTranspileDirectoryToOutputDir(t *testing.T) {

	prog := newProgram(t, map[string]string{
		"one/main.go": withDirectives(),
		"two/main.go": strings.Replace(withDirectives(), `"total"`, `"two"`, 1),
		"three/main.go": `package main

func main() {}
`,
	})
	before := snapshot(t, prog.dir)

	outDir := t.TempDir()
	mustRun(t, prog.dir, "transpile", ".", "-o", outDir)

	want := []string{"one/main.go", "two/main.go"}
	for _, rel := range want {
		data, err := os.ReadFile(filepath.Join(outDir, rel))
		if err != nil {
			t.Fatalf("expected transpiled %s: %v", rel, err)
		}
		if !strings.Contains(string(data), "Code generated by GompherMP") {
			t.Errorf("%s does not look transpiled:\n%s", rel, data)
		}
	}

	// A package without directives is skipped, not copied.
	if _, err := os.Stat(filepath.Join(outDir, "three", "main.go")); err == nil {
		t.Errorf("package without directives should not be written")
	}
	assertTreeUnchanged(t, prog.dir, before)
}

func TestNoPollutionOfSourceTree(t *testing.T) {

	prog := newProgram(t, map[string]string{
		"pkg/main.go": withDirectives(),
		"pkg/helper.go": `package main

func helper() {}
`,
	})
	before := snapshot(t, prog.dir)

	bin := filepath.Join(t.TempDir(), "pollution")
	mustRun(t, prog.dir, "build", "-race", "-o", bin, "./pkg")
	mustRun(t, prog.dir, "run", "./pkg")
	mustRun(t, prog.dir, "transpile", "./pkg/main.go")

	assertTreeUnchanged(t, prog.dir, before)

	// Explicitly ensure no gompher_*.go file exists anywhere below the module.
	err := filepath.Walk(prog.dir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if !info.IsDir() && strings.HasPrefix(info.Name(), "gompher_") && strings.HasSuffix(info.Name(), ".go") {
			t.Errorf("leftover generated file: %s", path)
		}
		if info.Name() == "overlay.json" {
			t.Errorf("leftover overlay: %s", path)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk: %v", err)
	}
}

func TestKeepTempPrintsDirectory(t *testing.T) {

	prog := newProgram(t, map[string]string{"main.go": withDirectives()})
	bin := filepath.Join(t.TempDir(), "keep")

	r := mustRun(t, prog.dir, "build", "-k", "-o", bin, "main.go")

	var tmpDir string
	for _, line := range strings.Split(r.stderr, "\n") {
		if strings.Contains(line, "keeping temp dir") {
			tmpDir = strings.TrimSpace(line[strings.LastIndex(line, " ")+1:])
		}
	}
	if tmpDir == "" {
		t.Fatalf("-k did not print the temp dir:\n%s", r.stderr)
	}
	defer os.RemoveAll(tmpDir)

	overlay := filepath.Join(tmpDir, "overlay.json")
	data, err := os.ReadFile(overlay)
	if err != nil {
		t.Fatalf("expected overlay at %s: %v", overlay, err)
	}
	if !strings.Contains(string(data), `"Replace"`) {
		t.Fatalf("overlay looks wrong:\n%s", data)
	}
}

func TestVerboseLogsPipeline(t *testing.T) {

	prog := newProgram(t, map[string]string{"main.go": withDirectives()})
	bin := filepath.Join(t.TempDir(), "verbose")

	r := mustRun(t, prog.dir, "build", "-v", "-o", bin, "main.go")
	for _, want := range []string{"discovered", "overlay", "transpiled"} {
		if !strings.Contains(r.stderr, want) {
			t.Errorf("verbose stderr misses %q:\n%s", want, r.stderr)
		}
	}

	// For test, -v belongs to the go toolchain; gompher logs need the long form.
	prog2 := newProgram(t, map[string]string{
		"pkg/p.go": `package pkg

import "testing"

func TestNoop(t *testing.T) {
	//gompher parallel
	{
		_ = 1
	}
}
`,
	})
	r = mustRun(t, prog2.dir, "test", "--gompher-verbose", "./pkg")
	if !strings.Contains(r.stderr, "overlay") {
		t.Errorf("--gompher-verbose misses pipeline logs:\n%s", r.stderr)
	}
}

func TestBuildFromDifferentWorkingDirectory(t *testing.T) {

	prog := newProgram(t, map[string]string{"pkg/main.go": withDirectives()})

	other := t.TempDir()
	bin := filepath.Join(t.TempDir(), "crossdir")

	// Run from a directory that is not the module root and target the file by
	// absolute path. Module resolution must still find the go.mod.
	mustRun(t, other, "build", "-o", bin, filepath.Join(prog.dir, "pkg", "main.go"))

	if got := runBinary(t, bin); got != directiveOutput {
		t.Fatalf("output = %q", got)
	}
}

func TestBuildRelativeOutputIsCallerRelative(t *testing.T) {

	prog := newProgram(t, map[string]string{"pkg/main.go": withDirectives()})

	// A relative -o is resolved against the caller's cwd, not the module root.
	other := t.TempDir()
	mustRun(t, other, "build", "-o", "outbin", filepath.Join(prog.dir, "pkg", "main.go"))

	if _, err := os.Stat(filepath.Join(other, "outbin")); err != nil {
		t.Fatalf("output was not written relative to the caller: %v", err)
	}
}

func TestBenchmarkInvocation(t *testing.T) {

	// benchmarks/run.sh calls exactly: gompher build -o /tmp/bench_matmul benchmarks/matmul/main.go
	repo := repoRoot(t)
	out := filepath.Join(t.TempDir(), "bench_matmul")

	mustRun(t, repo, "build", "-o", out, "benchmarks/matmul/main.go")
	if _, err := os.Stat(out); err != nil {
		t.Fatalf("benchmark build produced no binary: %v", err)
	}
}

func TestErrorHandling(t *testing.T) {

	prog := newProgram(t, map[string]string{
		"bad.go": `package main

func main() {
	//gompher bogusdirective
	{
	}
}
`,
		"clean.go": `package main

func main() {}
`,
	})
	before := snapshot(t, prog.dir)

	tests := []struct {
		name string
		args []string
		want string
	}{
		{"unknown subcommand", []string{"frobnicate"}, "unknown subcommand"},
		{"missing file", []string{"build", "nope.go"}, "cannot access"},
		{"invalid directive", []string{"build", "bad.go"}, "bogusdirective"},
		{"transpile missing file", []string{"transpile", "nope.go"}, "cannot access"},
		{"transpile dir without -o", []string{"transpile", "."}, "-o <dir> is required"},
		{"output without value", []string{"build", "-o"}, "needs a value"},
	}

	for _, tc := range tests {
		r := runIn(t, prog.dir, "", tc.args...)
		if r.code == 0 {
			t.Errorf("%s: expected failure, got exit 0\nstdout:\n%s", tc.name, r.stdout)
			continue
		}
		if !strings.Contains(r.stderr, tc.want) {
			t.Errorf("%s: stderr misses %q:\n%s", tc.name, tc.want, r.stderr)
		}
	}

	assertTreeUnchanged(t, prog.dir, before)
}

func TestOutputFlagValueThatLooksLikeHelp(t *testing.T) {
	prog := newProgram(t, map[string]string{"clean.go": `package main

func main() {}
`})

	// `-o -h` must treat -h as a path, not as --help. go build accepts the
	// path, so the command succeeds and prints no help text.
	r := runIn(t, prog.dir, "", "build", "-o", "-h", "clean.go")
	if strings.Contains(r.stdout, "Usage: gompher build") {
		t.Fatalf("-h was intercepted as help even though it was the value of -o")
	}
	if r.code != 0 {
		t.Fatalf("go build with -o -h failed unexpectedly: %s", r.stderr)
	}
	if _, err := os.Stat(filepath.Join(prog.dir, "-h")); err != nil {
		t.Fatalf("expected the output file named -h: %v", err)
	}
}

func TestBuildPackageWithNoDirectives(t *testing.T) {
	prog := newProgram(t, map[string]string{"clean.go": `package main

import "fmt"

func main() { fmt.Println("plain") }
`})
	before := snapshot(t, prog.dir)

	bin := filepath.Join(t.TempDir(), "plain")
	mustRun(t, prog.dir, "build", "-o", bin, "clean.go")
	if got := runBinary(t, bin); got != "plain" {
		t.Fatalf("output = %q", got)
	}
	assertTreeUnchanged(t, prog.dir, before)
}

func TestBuildMultipleFilesSamePackage(t *testing.T) {
	prog := newProgram(t, map[string]string{
		"a.go": `package main

func message() string { return "from a" }
`,
		"main.go": `package main

import "fmt"

func main() {
	total := 0
	//gompher parallel for reduction(+:total)
	for i := 1; i <= 4; i++ {
		total += i
	}
	fmt.Println(message(), total)
}
`,
	})
	before := snapshot(t, prog.dir)

	bin := filepath.Join(t.TempDir(), "multi")
	mustRun(t, prog.dir, "build", "-o", bin, "main.go", "a.go")
	if got := runBinary(t, bin); got != "from a 10" {
		t.Fatalf("output = %q", got)
	}
	assertTreeUnchanged(t, prog.dir, before)
}

// checkClean is a directive-bearing program with no analysis findings.
func checkClean() string {
	return `package main

func main() {
	total := 0
	//gompher parallel for reduction(+:total)
	for i := 0; i < 4; i++ {
		total += i
	}
	_ = total
}
`
}

// checkSharedWrite is a directive-bearing program with a real unsynchronized
// shared write: sum accumulates without a reduction.
func checkSharedWrite() string {
	return `package main

func main() {
	sum := 0
	//gompher parallel for
	for i := 0; i < 4; i++ {
		sum += i
	}
	_ = sum
}
`
}

func TestCheckCleanCode(t *testing.T) {
	prog := newProgram(t, map[string]string{"main.go": checkClean()})
	before := snapshot(t, prog.dir)

	r := mustRun(t, prog.dir, "check", "main.go")
	if strings.TrimSpace(r.stderr) != "" {
		t.Fatalf("check on clean code wrote to stderr:\n%s", r.stderr)
	}
	if strings.TrimSpace(r.stdout) != "" {
		t.Fatalf("check on clean code wrote to stdout:\n%s", r.stdout)
	}
	assertTreeUnchanged(t, prog.dir, before)
}

func TestCheckSharedWriteWarning(t *testing.T) {
	prog := newProgram(t, map[string]string{"main.go": checkSharedWrite()})
	before := snapshot(t, prog.dir)

	// Warnings alone do not fail by default.
	r := runIn(t, prog.dir, "", "check", "main.go")
	if r.code != 0 {
		t.Fatalf("check without --strict exited %d, want 0\nstderr:\n%s", r.code, r.stderr)
	}
	if !strings.Contains(r.stderr, "GOMPHER101") {
		t.Fatalf("check did not report GOMPHER101:\n%s", r.stderr)
	}
	if !strings.Contains(r.stderr, "main.go:") {
		t.Fatalf("diagnostic does not reference the source file:\n%s", r.stderr)
	}

	// --strict turns warnings into a failure.
	r = runIn(t, prog.dir, "", "check", "--strict", "main.go")
	if r.code != 1 {
		t.Fatalf("check --strict exited %d, want 1\nstderr:\n%s", r.code, r.stderr)
	}
	if !strings.Contains(r.stderr, "GOMPHER101") {
		t.Fatalf("check --strict did not report GOMPHER101:\n%s", r.stderr)
	}
	assertTreeUnchanged(t, prog.dir, before)
}

func TestCheckJSONOutput(t *testing.T) {
	prog := newProgram(t, map[string]string{"main.go": checkSharedWrite()})

	r := runIn(t, prog.dir, "", "check", "--json", "main.go")
	if r.code != 0 {
		t.Fatalf("check --json exited %d, want 0\nstderr:\n%s", r.code, r.stderr)
	}

	var diags []struct {
		File     string `json:"file"`
		Line     int    `json:"line"`
		Column   int    `json:"column"`
		Severity string `json:"severity"`
		Code     string `json:"code"`
		Message  string `json:"message"`
		Hint     string `json:"hint"`
	}
	if err := json.Unmarshal([]byte(r.stdout), &diags); err != nil {
		t.Fatalf("check --json output is not valid JSON: %v\n%s", err, r.stdout)
	}
	if len(diags) == 0 {
		t.Fatalf("check --json reported no diagnostics:\n%s", r.stdout)
	}
	if diags[0].Code != "GOMPHER101" || diags[0].Severity != "warning" {
		t.Fatalf("unexpected first diagnostic: %+v", diags[0])
	}
	if diags[0].Line == 0 || diags[0].Column == 0 {
		t.Fatalf("diagnostic misses a source position: %+v", diags[0])
	}
}

func TestCheckJSONCleanIsArray(t *testing.T) {
	prog := newProgram(t, map[string]string{"main.go": checkClean()})

	r := mustRun(t, prog.dir, "check", "--json", "main.go")
	var diags []json.RawMessage
	if err := json.Unmarshal([]byte(r.stdout), &diags); err != nil {
		t.Fatalf("clean --json output is not a JSON array: %v\n%s", err, r.stdout)
	}
	if len(diags) != 0 {
		t.Fatalf("clean code produced %d diagnostics:\n%s", len(diags), r.stdout)
	}
}

func TestCheckValidationError(t *testing.T) {
	prog := newProgram(t, map[string]string{
		"main.go": `package main

func main() {
	//gompher for
	for i := 0; i < 4; i++ {
		_ = i
	}
}
`,
	})
	before := snapshot(t, prog.dir)

	r := runIn(t, prog.dir, "", "check", "main.go")
	if r.code != 1 {
		t.Fatalf("check with a validation error exited %d, want 1\nstderr:\n%s", r.code, r.stderr)
	}
	if !strings.Contains(r.stderr, "GOMPHER001") {
		t.Fatalf("check did not report GOMPHER001:\n%s", r.stderr)
	}
	assertTreeUnchanged(t, prog.dir, before)
}

func TestBuildStderrRemapsOverlayPaths(t *testing.T) {
	// The directive makes the file go through the overlay; the type error makes
	// go build print a diagnostic. The temp overlay path must be rewritten to
	// the original source file.
	prog := newProgram(t, map[string]string{
		"main.go": `package main

func main() {
	total := 0
	//gompher parallel for reduction(+:total)
	for i := 0; i < 4; i++ {
		total += i
	}
	var wrong string = total
	_ = wrong
}
`,
	})
	before := snapshot(t, prog.dir)

	r := runIn(t, prog.dir, "", "build", "main.go")
	if r.code == 0 {
		t.Fatalf("build with a type error unexpectedly succeeded")
	}
	if strings.Contains(r.stderr, "gompher-overlay-") {
		t.Fatalf("stderr still contains a temp overlay path:\n%s", r.stderr)
	}
	if !strings.Contains(r.stderr, "main.go:") {
		t.Fatalf("stderr does not reference the original source:\n%s", r.stderr)
	}
	assertTreeUnchanged(t, prog.dir, before)
}
