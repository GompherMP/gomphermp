package analyzer

import (
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gomphermp/gomphermp/internal/parser"
)

// repoRoot returns the module root from the analyzer package directory.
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

// loadPackages parses every package directory below root. Files are grouped by
// directory, and each directory shares a single token.FileSet like the CLI.
func loadPackages(t *testing.T, root string) [][]*parser.ParseResult {
	t.Helper()

	var groups [][]*parser.ParseResult
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return nil
		}
		entries, err := os.ReadDir(path)
		if err != nil {
			return err
		}
		var files []string
		for _, e := range entries {
			if !e.IsDir() && strings.HasSuffix(e.Name(), ".go") {
				files = append(files, filepath.Join(path, e.Name()))
			}
		}
		if len(files) == 0 {
			return nil
		}
		fset := token.NewFileSet()
		var results []*parser.ParseResult
		for _, f := range files {
			res, err := parser.ParseFile(fset, f, nil)
			if err != nil {
				t.Fatalf("parse %s: %v", f, err)
			}
			results = append(results, res)
		}
		groups = append(groups, results)
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", root, err)
	}
	return groups
}

// analyzeSource parses and analyzes one synthetic file.
func analyzeSource(t *testing.T, src string) []Diagnostic {
	t.Helper()
	result, err := parser.Parse("fixture.go", src)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	return AnalyzeFile(result)
}

// onlyCode filters diagnostics to one code.
func onlyCode(diags []Diagnostic, code string) []Diagnostic {
	var out []Diagnostic
	for _, d := range diags {
		if d.Code == code {
			out = append(out, d)
		}
	}
	return out
}

// TestExamplesAndBenchmarksClean enforces the zero-false-positive invariant:
// every shipped example and benchmark analyzes without any diagnostic.
func TestExamplesAndBenchmarksClean(t *testing.T) {
	root := repoRoot(t)
	for _, sub := range []string{"examples", "benchmarks"} {
		groups := loadPackages(t, filepath.Join(root, sub))
		if len(groups) == 0 {
			t.Fatalf("no packages found under %s", sub)
		}
		for _, group := range groups {
			for _, d := range AnalyzePackage(group) {
				t.Errorf("false positive in %s: %s", sub, d)
			}
		}
	}
}

func TestDetectsUnsynchronizedSharedWrite(t *testing.T) {
	tests := []struct {
		name     string
		src      string
		wantLine int
		wantHint string
	}{
		{
			name: "reduction missing",
			src: `package main

func main() {
	sum := 0
	//gompher parallel for
	for i := 0; i < 10; i++ {
		sum += i
	}
	_ = sum
}
`,
			wantLine: 7,
			wantHint: "reduction(+:sum)",
		},
		{
			name: "increment missing atomic",
			src: `package main

func main() {
	count := 0
	//gompher parallel for
	for i := 0; i < 10; i++ {
		count++
	}
	_ = count
}
`,
			wantLine: 7,
			wantHint: "reduction(+:count)",
		},
		{
			name: "parallel private missing",
			src: `package main

func main() {
	tmp := 0
	//gompher parallel
	{
		tmp = 1
	}
	_ = tmp
}
`,
			wantLine: 7,
			wantHint: "private(tmp)",
		},
		{
			name: "constant shared index",
			src: `package main

func main() {
	arr := make([]int, 10)
	//gompher parallel for
	for i := 0; i < 10; i++ {
		arr[0] = i
	}
	_ = arr
}
`,
			wantLine: 7,
			wantHint: "private(arr)",
		},
		{
			name: "two sections write same variable",
			src: `package main

func main() {
	shared := 0
	//gompher parallel sections
	{
		//gompher section
		{
			shared = 1
		}
		//gompher section
		{
			shared = 2
		}
	}
	_ = shared
}
`,
			wantLine: 9,
			wantHint: "private(shared)",
		},
		{
			name: "task writes outer without depend",
			src: `package main

func main() {
	data := 0
	//gompher taskgroup
	{
		//gompher task
		{
			data = 1
		}
	}
	_ = data
}
`,
			wantLine: 9,
			wantHint: "private(data)",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			diags := onlyCode(analyzeSource(t, tc.src), CodeSharedWrite)
			if len(diags) == 0 {
				t.Fatalf("expected GOMPHER101, got none")
			}
			if diags[0].Pos.Line != tc.wantLine {
				t.Errorf("line = %d, want %d (%s)", diags[0].Pos.Line, tc.wantLine, diags[0])
			}
			if !strings.Contains(diags[0].Hint, tc.wantHint) {
				t.Errorf("hint = %q, want substring %q", diags[0].Hint, tc.wantHint)
			}
			if diags[0].Severity != SeverityWarning {
				t.Errorf("severity = %v, want warning", diags[0].Severity)
			}
		})
	}
}

func TestNoWarningForSafePatterns(t *testing.T) {
	tests := []struct {
		name string
		src  string
	}{
		{
			name: "indexed write by loop variable",
			src: `package main

func main() {
	out := make([]int, 10)
	//gompher parallel for
	for i := 0; i < 10; i++ {
		out[i] = i
	}
	_ = out
}
`,
		},
		{
			name: "2d indexed write",
			src: `package main

func main() {
	c := make([][]int, 10)
	for i := range c {
		c[i] = make([]int, 10)
	}
	//gompher parallel for
	for i := 0; i < 10; i++ {
		for j := 0; j < 10; j++ {
			c[i][j] = i + j
		}
	}
	_ = c
}
`,
		},
		{
			name: "reduction present",
			src: `package main

func main() {
	sum := 0
	//gompher parallel for reduction(+:sum)
	for i := 0; i < 10; i++ {
		sum += i
	}
	_ = sum
}
`,
		},
		{
			name: "atomic update",
			src: `package main

func main() {
	count := 0
	//gompher parallel for
	for i := 0; i < 10; i++ {
		//gompher atomic update
		count++
	}
	_ = count
}
`,
		},
		{
			name: "critical block",
			src: `package main

func main() {
	count := 0
	//gompher parallel
	{
		//gompher critical
		{
			count++
		}
	}
	_ = count
}
`,
		},
		{
			name: "single block",
			src: `package main

func main() {
	x := 0
	//gompher parallel
	{
		//gompher single
		{
			x = 1
		}
	}
	_ = x
}
`,
		},
		{
			name: "master block",
			src: `package main

func main() {
	x := 0
	//gompher parallel
	{
		//gompher master
		{
			x = 1
		}
	}
	_ = x
}
`,
		},
		{
			name: "task depend out",
			src: `package main

func main() {
	data := 0
	//gompher taskgroup
	{
		//gompher task depend(out:data)
		{
			data = 25
		}
	}
	_ = data
}
`,
		},
		{
			name: "disjoint sections",
			src: `package main

func main() {
	a := 0
	b := 0
	//gompher parallel sections
	{
		//gompher section
		{
			a = 1
		}
		//gompher section
		{
			b = 2
		}
	}
	_, _ = a, b
}
`,
		},
		{
			name: "private parallel",
			src: `package main

func main() {
	tmp := 0
	//gompher parallel private(tmp)
	{
		tmp = 1
		_ = tmp
	}
}
`,
		},
		{
			name: "local declaration in region",
			src: `package main

func main() {
	//gompher parallel for
	for i := 0; i < 10; i++ {
		local := i * 2
		_ = local
	}
}
`,
		},
		{
			name: "task disjoint indexed outputs",
			src: `package main

func main() {
	results := make([]int, 4)
	//gompher taskgroup
	{
		for i := 0; i < 4; i++ {
			//gompher task firstprivate(i)
			{
				results[i] = i * i
			}
		}
	}
	_ = results
}
`,
		},
		{
			name: "taskloop indexed",
			src: `package main

func main() {
	results := make([]int, 16)
	//gompher taskloop
	for i := 0; i < 16; i++ {
		results[i] = i
	}
	_ = results
}
`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			for _, d := range analyzeSource(t, tc.src) {
				if d.Code == CodeSharedWrite {
					t.Errorf("unexpected GOMPHER101: %s", d)
				}
			}
		})
	}
}

func TestValidationErrorSurfaced(t *testing.T) {
	src := `package main

func main() {
	//gompher for
	for i := 0; i < 10; i++ {
		_ = i
	}
}
`
	diags := analyzeSource(t, src)
	if len(diags) == 0 {
		t.Fatal("expected a validation diagnostic")
	}
	if diags[0].Code != CodeValidation || diags[0].Severity != SeverityError {
		t.Fatalf("got %s (%s), want %s error", diags[0].Code, diags[0].Severity, CodeValidation)
	}
	if diags[0].Pos.Line != 4 {
		t.Errorf("line = %d, want 4", diags[0].Pos.Line)
	}
	if !strings.Contains(diags[0].String(), "GOMPHER001") {
		t.Errorf("String() misses the code: %s", diags[0].String())
	}
}

func TestDiagnosticString(t *testing.T) {
	d := Diagnostic{
		Pos:      token.Position{Filename: "file.go", Line: 12, Column: 5},
		Severity: SeverityWarning,
		Code:     CodeSharedWrite,
		Message:  "boom",
		Hint:     "fix it",
	}
	if got, want := d.String(), "file.go:12:5: warning [GOMPHER101]: boom (hint: fix it)"; got != want {
		t.Errorf("String() = %q, want %q", got, want)
	}
}

func TestPackageMultiFileResolution(t *testing.T) {
	// The written variable lives in a sibling file; only a package-wide
	// type-check can resolve it as an outer, shared variable.
	fset := token.NewFileSet()
	main, err := parser.ParseFile(fset, "main.go", `package main

func main() {
	//gompher parallel for
	for i := 0; i < 10; i++ {
		total += i
	}
}
`)
	if err != nil {
		t.Fatalf("parse main: %v", err)
	}
	vars, err := parser.ParseFile(fset, "vars.go", `package main

var total int
`)
	if err != nil {
		t.Fatalf("parse vars: %v", err)
	}

	diags := onlyCode(AnalyzePackage([]*parser.ParseResult{main, vars}), CodeSharedWrite)
	if len(diags) != 1 {
		t.Fatalf("expected one GOMPHER101, got %d: %v", len(diags), diags)
	}
	if diags[0].Pos.Filename != "main.go" || diags[0].Pos.Line != 6 {
		t.Errorf("position = %s, want main.go:6", diags[0].Pos)
	}
}

func TestSuspiciousTaskOutsideScope(t *testing.T) {
	// A bare task with no taskgroup/parallel scope is suspicious (GOMPHER102),
	// but a well-scoped task is not.
	bare := `package main

func main() {
	//gompher task
	{
		_ = 1
	}
}
`
	diags := onlyCode(analyzeSource(t, bare), CodeSuspicious)
	if len(diags) == 0 {
		t.Fatal("expected a GOMPHER102 warning for a task outside any scope")
	}
	if diags[0].Severity != SeverityWarning {
		t.Errorf("severity = %v, want warning", diags[0].Severity)
	}

	scoped := `package main

func main() {
	//gompher taskgroup
	{
		//gompher task
		{
			_ = 1
		}
	}
}
`
	if diags := onlyCode(analyzeSource(t, scoped), CodeSuspicious); len(diags) != 0 {
		t.Errorf("scoped task warned unexpectedly: %v", diags)
	}
}

func TestSuspiciousSharedClauseWithRace(t *testing.T) {
	src := `package main

func main() {
	total := 0
	//gompher parallel shared(total)
	{
		total = 1
	}
	_ = total
}
`
	diags := onlyCode(analyzeSource(t, src), CodeSuspicious)
	if len(diags) == 0 {
		t.Fatal("expected a GOMPHER102 warning for shared(total) written unsynchronized")
	}
	if diags[0].Pos.Line != 5 {
		t.Errorf("GOMPHER102 line = %d, want 5", diags[0].Pos.Line)
	}
}

func TestAnalysisDoesNotCrashOnBadTypecheck(t *testing.T) {
	// Unresolvable identifiers must degrade gracefully, not panic.
	src := `package main

func main() {
	//gompher parallel for
	for i := 0; i < 4; i++ {
		unknownName += i
	}
}
`
	_ = AnalyzeFile(mustParse(t, src))
}

func mustParse(t *testing.T, src string) *parser.ParseResult {
	t.Helper()
	result, err := parser.Parse("fixture.go", src)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	return result
}

func TestSectionsPartitionedIndexedWriteSafe(t *testing.T) {
	// Different sections writing disjoint slices through different indices are
	// a classic disjoint-sections pattern and must not warn.
	src := `package main

func main() {
	data := make([]int, 100)
	//gompher parallel sections
	{
		//gompher section
		{
			for i := 0; i < 50; i++ {
				data[i] = i
			}
		}
		//gompher section
		{
			for i := 50; i < 100; i++ {
				data[i] = i
			}
		}
	}
	_ = data
}
`
	for _, d := range analyzeSource(t, src) {
		if d.Code == CodeSharedWrite {
			t.Errorf("unexpected GOMPHER101: %s", d)
		}
	}
}
