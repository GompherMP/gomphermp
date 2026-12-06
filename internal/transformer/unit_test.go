package transformer

import (
	"go/token"
	"strings"
	"testing"

	"github.com/gomphermp/gomphermp/internal/parser"
	"github.com/gomphermp/gomphermp/internal/printer"
)

func parseAndFormat(t *testing.T, src string) string {
	t.Helper()
	result, err := parser.Parse("test.go", src)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if _, err := Transform(result); err != nil {
		t.Fatalf("transform: %v", err)
	}
	out, err := printer.Format(result)
	if err != nil {
		t.Fatalf("format: %v", err)
	}
	return string(out)
}

func expectTransformError(t *testing.T, src, want string) {
	t.Helper()
	result, err := parser.Parse("test.go", src)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if _, err := Transform(result); err == nil {
		t.Fatalf("expected error containing %q, got nil", want)
	} else if !strings.Contains(err.Error(), want) {
		t.Fatalf("expected error containing %q, got: %v", want, err)
	}
}

func expectContains(t *testing.T, out string, parts ...string) {
	t.Helper()
	for _, part := range parts {
		if !strings.Contains(out, part) {
			t.Fatalf("expected output to contain %q\noutput:\n%s", part, out)
		}
	}
}

func expectNotContains(t *testing.T, out, part string) {
	t.Helper()
	if strings.Contains(out, part) {
		t.Fatalf("expected output not to contain %q\noutput:\n%s", part, out)
	}
}

// --- Public API -------------------------------------------------------------

func TestTransformNilAndEmpty(t *testing.T) {
	got, err := Transform(nil)
	if err != nil || got != nil {
		t.Fatalf("Transform(nil) = (%v, %v), want (nil, nil)", got, err)
	}
	if err := Validate(nil); err != nil {
		t.Fatalf("Validate(nil) = %v", err)
	}
	if err := Validate(&parser.ParseResult{}); err != nil {
		t.Fatalf("Validate(empty) = %v", err)
	}
	if got, err := Transform(&parser.ParseResult{}); err != nil || got == nil {
		t.Fatalf("Transform(empty ParseResult) = (%v, %v)", got, err)
	}
	if err := TransformPackage([]*parser.ParseResult{{}}); err != nil {
		t.Fatalf("TransformPackage(all nil files) = %v", err)
	}

	src := "package main\n\nfunc main() {}\n"
	result, err := parser.Parse("test.go", src)
	if err != nil {
		t.Fatal(err)
	}
	out, err := Transform(result)
	if err != nil {
		t.Fatalf("Transform empty: %v", err)
	}
	if out != result {
		t.Fatal("Transform should return the same ParseResult")
	}
	formatted, err := printer.Format(result)
	if err != nil {
		t.Fatal(err)
	}
	expectNotContains(t, string(formatted), "__gompher_rt")
}

// --- Validation: nesting ----------------------------------------------------

func TestValidateRequiresParallel(t *testing.T) {
	expectTransformError(t, `package main
func main() {
	//gompher for
	for i := 0; i < 3; i++ {
		_ = i
	}
}
`, "must appear inside a //gompher parallel region")

	expectTransformError(t, `package main
func main() {
	//gompher barrier
	_ = 1
}
`, "must appear inside a //gompher parallel region")

	expectTransformError(t, `package main
func main() {
	//gompher single
	{ _ = 1 }
}
`, "must appear inside a //gompher parallel region")
}

func TestValidateIllegalNesting(t *testing.T) {
	expectTransformError(t, `package main
func main() {
	//gompher parallel
	{
		//gompher critical
		{
			//gompher for
			for i := 0; i < 3; i++ {
				_ = i
			}
		}
	}
}
`, `must not be nested inside "critical"`)

	expectTransformError(t, `package main
func main() {
	//gompher parallel
	{
		//gompher for
		for i := 0; i < 3; i++ {
			//gompher barrier
			_ = i
		}
	}
}
`, `must not be nested inside "for"`)

	expectTransformError(t, `package main
func main() {
	//gompher task
	{
		//gompher single
		{ _ = 1 }
	}
}
`, `must not be nested inside "task"`)

	expectTransformError(t, `package main
func main() {
	//gompher parallel
	{
		f := func() {
			//gompher barrier
			_ = 1
		}
		_ = f
	}
}
`, "function literal")
}

func TestValidateNestedParallelAllowed(t *testing.T) {
	out := parseAndFormat(t, `package main
func main() {
	//gompher parallel
	{
		//gompher parallel
		{
			_ = 1
		}
	}
}
`)
	expectContains(t, out, "__gmp_t_1.Parallel(", "__gmp_t_2")
}

// --- Validation: clauses ----------------------------------------------------

func TestValidateClauseConflicts(t *testing.T) {
	cases := []struct {
		name   string
		src    string
		target string
		want   string
	}{
		{
			name: "private and firstprivate",
			src:  "//gompher parallel private(x) firstprivate(x)",
			want: "conflicting private and firstprivate",
		},
		{
			name: "duplicate in one clause",
			src:  "//gompher parallel private(x, x)",
			want: "duplicate variable",
		},
		{
			name: "private and reduction",
			src:  "//gompher parallel private(x) reduction(+:x)",
			want: "conflicting private and reduction",
		},
		{
			name:   "firstprivate and lastprivate",
			src:    "//gompher parallel for firstprivate(x) lastprivate(x)",
			target: "for i := 0; i < 1; i++ {\n\t\t_ = x\n\t\t_ = i\n\t}",
			want:   "conflicting firstprivate and lastprivate",
		},
		{
			name: "shared and private",
			src:  "//gompher parallel shared(x) private(x)",
			want: "conflicting shared and private",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			target := tc.target
			if target == "" {
				target = "{\n\t\t_ = x\n\t}"
			}
			src := "package main\nfunc main() {\n\tx := 0\n\t" + tc.src + "\n\t" + target + "\n}\n"
			expectTransformError(t, src, tc.want)
		})
	}
}

// --- Validation: control flow ----------------------------------------------

func TestValidateControlFlow(t *testing.T) {
	expectTransformError(t, `package main
func main() {
	//gompher parallel
	{
		return
	}
}
`, "return is not allowed")

	expectTransformError(t, `package main
func main() {
	//gompher parallel
	{
		defer func() {}()
	}
}
`, "defer is not allowed")

	expectTransformError(t, `package main
func main() {
L:
	for i := 0; i < 1; i++ {
		//gompher parallel
		{
			goto L
		}
	}
}
`, "goto may not jump across")

	expectTransformError(t, `package main
func main() {
	//gompher parallel
	{
		//gompher for
		for i := 0; i < 3; i++ {
			break
		}
	}
}
`, "break")

	expectTransformError(t, `package main
func main() {
	//gompher parallel
	{
		//gompher single
		{
			break
		}
	}
}
`, "break")
}

func TestValidateControlFlowAllowed(t *testing.T) {
	// A return inside a nested function literal is legal.
	parseAndFormat(t, `package main
func main() {
	//gompher parallel
	{
		f := func() int { return 1 }
		_ = f
	}
}
`)

	// continue targets the parallelized loop and is safe in the chunk loop.
	parseAndFormat(t, `package main
func main() {
	//gompher parallel
	{
		//gompher for
		for i := 0; i < 10; i++ {
			if i%2 == 0 {
				continue
			}
			_ = i
		}
	}
}
`)

	// break/continue inside a nested loop are fine.
	parseAndFormat(t, `package main
func main() {
	//gompher parallel
	{
		//gompher for
		for i := 0; i < 10; i++ {
			for j := 0; j < 3; j++ {
				if j == 1 {
					break
				}
				continue
			}
			_ = i
		}
	}
}
`)

	// goto to a label inside the same body is fine.
	parseAndFormat(t, `package main
func main() {
	//gompher parallel
	{
		goto done
	done:
		_ = 1
	}
}
`)
}

func TestPointDirectiveOrderPreserved(t *testing.T) {
	out := parseAndFormat(t, `package main
func main() {
	//gompher parallel
	{
		//gompher barrier

		//gompher taskwait
		_ = 1
	}
}
`)
	barrier := strings.Index(out, "Barrier()")
	taskwait := strings.Index(out, "Taskwait()")
	if barrier < 0 || taskwait < 0 {
		t.Fatalf("missing generated point call:\n%s", out)
	}
	if barrier > taskwait {
		t.Fatalf("barrier/taskwait order reversed:\n%s", out)
	}
}

// --- Type resolution --------------------------------------------------------

func TestTypeResolutionLocalNamedType(t *testing.T) {
	out := parseAndFormat(t, `package main
type Point struct{ X int }
func main() {
	var s Point
	//gompher parallel private(s)
	{
		s.X = 1
	}
}
`)
	expectContains(t, out, "var s Point")
	expectNotContains(t, out, "main.Point")
}

func TestTypeResolutionLatePackageVariable(t *testing.T) {
	out := parseAndFormat(t, `package main
func main() {
	//gompher parallel firstprivate(later)
	{
		_ = later
	}
}
var later = 7
`)
	expectContains(t, out, "__gmp_fp_1_later := later", "later := __gmp_fp_1_later")
}

func TestTypeResolutionIgnoresSiblingShadows(t *testing.T) {
	out := parseAndFormat(t, `package main
func helper() {
	later := 99
	_ = later
}
func main() {
	//gompher parallel firstprivate(later)
	{
		_ = later
	}
}
var later = 7
`)
	expectContains(t, out, "__gmp_fp_1_later := later")
}

func TestTypeResolutionUsesImportAlias(t *testing.T) {
	out := parseAndFormat(t, `package main
import myfmt "fmt"
func main() {
	var s myfmt.Stringer
	//gompher parallel private(s)
	{
		_ = s
	}
}
`)
	expectContains(t, out, "var s myfmt.Stringer")
	expectNotContains(t, out, "var s fmt.Stringer")
}

func TestTypeResolutionRejectsNonVariables(t *testing.T) {
	expectTransformError(t, `package main
type SomeType int
func main() {
	//gompher parallel private(SomeType)
	{
		_ = 1
	}
}
`, "not a variable")

	expectTransformError(t, `package main
type S struct{ field int }
func main() {
	var s S
	_ = s
	//gompher parallel private(field)
	{
		_ = 1
	}
}
`, "cannot resolve variable")
}

func TestTypeResolutionInvalidType(t *testing.T) {
	expectTransformError(t, `package main
func main() {
	//gompher parallel private(x)
	{
		_ = x
	}
}
var x = missing
`, "invalid")
}

// --- Imports and hygiene ----------------------------------------------------

func TestImportsDedicatedRuntimeAlias(t *testing.T) {
	out := parseAndFormat(t, `package main
func main() {
	//gompher parallel
	{
		_ = 1
	}
}
`)
	expectContains(t, out, `__gompher_rt "github.com/gomphermp/gomphermp/pkg/runtime"`)
}

func TestImportsDoNotCollideWithStdlibRuntime(t *testing.T) {
	out := parseAndFormat(t, `package main
import (
	"fmt"
	"runtime"
)
func main() {
	//gompher parallel
	{
		_ = 1
	}
	fmt.Println(runtime.NumCPU() > 0)
}
`)
	expectContains(t, out, `__gompher_rt "github.com/gomphermp/gomphermp/pkg/runtime"`)
	expectContains(t, out, "runtime.NumCPU()")
}

func TestImportsAlwaysUseDedicatedRuntimeAlias(t *testing.T) {
	out := parseAndFormat(t, `package main
import rt "github.com/gomphermp/gomphermp/pkg/runtime"
func main() {
	//gompher parallel
	{
		_ = rt.PoolSize()
	}
}
`)
	expectContains(t, out, "rt.PoolSize()", "__gompher_rt.Parallel(", `__gompher_rt "github.com/gomphermp/gomphermp/pkg/runtime"`)
}

func TestImportsAlwaysUseDedicatedSyncAlias(t *testing.T) {
	out := parseAndFormat(t, `package main
import "sync"
func main() {
	var mu sync.Mutex
	_ = mu
	sum := 0
	//gompher parallel for reduction(+:sum)
	for i := 0; i < 3; i++ {
		sum += i
	}
}
`)
	expectContains(t, out, "sync.Mutex", "__gompher_sync.Mutex", `__gompher_sync "sync"`)
}

func TestImportsNoUnsafeForDepend(t *testing.T) {
	out := parseAndFormat(t, `package main
func main() {
	a := make([]int, 2)
	//gompher taskgroup
	{
		//gompher task depend(out:a[0])
		{ a[0] = 1 }
	}
}
`)
	expectContains(t, out, "__gompher_rt.Out(&a[0])")
	expectNotContains(t, out, `"unsafe"`)
}

// --- Loop codegen -----------------------------------------------------------

func TestCodegenSubtractionReductionCombinesWithAddAssign(t *testing.T) {
	out := parseAndFormat(t, `package main
func main() {
	sub := 0
	//gompher parallel for reduction(-:sub)
	for i := 0; i < 3; i++ {
		sub -= i
	}
}
`)
	expectContains(t, out, "*__gmp_red_1_sub += sub")
	expectNotContains(t, out, "*__gmp_red_1_sub -= sub")
}

func TestCodegenSchedules(t *testing.T) {
	out := parseAndFormat(t, `package main
func main() {
	a, b, c := 0, 0, 0
	//gompher parallel for reduction(+:a) schedule(static)
	for i := 0; i < 3; i++ {
		a += i
	}
	//gompher parallel for reduction(+:b) schedule(dynamic, 2)
	for i := 0; i < 3; i++ {
		b += i
	}
	//gompher parallel for reduction(+:c) schedule(guided, 2)
	for i := 0; i < 3; i++ {
		c += i
	}
}
`)
	expectContains(t, out, "ScheduleStatic", "ScheduleDynamic", "ScheduleGuided")
}

func TestCodegenNonIntLoopVariable(t *testing.T) {
	out := parseAndFormat(t, `package main
func main() {
	var sum int64
	//gompher parallel for reduction(+:sum)
	for i := int64(0); i < 10; i++ {
		sum += i
	}
}
`)
	expectContains(t, out, "int64(__gmp_iter_", "__gmp_step_1 := int64(1)")
}

func TestCodegenLoopErrors(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want string
	}{
		{
			name: "zero step",
			src:  "for i := 0; i < 10; i += 0 {\n\t\t_ = i\n\t}",
			want: "positive constant",
		},
		{
			name: "negative add step",
			src:  "for i := 0; i < 10; i += -1 {\n\t\t_ = i\n\t}",
			want: "positive constant",
		},
		{
			name: "negative sub step",
			src:  "for i := 10; i > 0; i -= -1 {\n\t\t_ = i\n\t}",
			want: "positive constant",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src := "package main\nfunc main() {\n\t//gompher parallel for\n\t" + tc.src + "\n}\n"
			expectTransformError(t, src, tc.want)
		})
	}

	expectTransformError(t, `package main
func main() {
	i := 0
	//gompher parallel for
	for i = 0; i < 10; i++ {
		_ = i
	}
}
`, "require `:=`")
}

func TestCodegenRangeErrors(t *testing.T) {
	expectTransformError(t, `package main
func main() {
	m := map[int]int{}
	//gompher parallel for
	for _, v := range m {
		_ = v
	}
}
`, "range over a map")

	expectTransformError(t, `package main
func main() {
	ch := make(chan int)
	//gompher parallel for
	for v := range ch {
		_ = v
	}
}
`, "range over a channel")
}

// --- Atomic codegen ---------------------------------------------------------

func TestAtomicTypeDispatch(t *testing.T) {
	out := parseAndFormat(t, `package main
func main() {
	var a int64
	//gompher atomic
	a++
	//gompher atomic read
	b := a
	//gompher atomic write
	a = b

	var f float64
	//gompher atomic
	f += 1.5
	//gompher atomic read
	g := f
	_ = g
}
`)
	expectContains(t, out, "AtomicAddInt64", "AtomicLoadInt64", "AtomicStoreInt64", "AtomicAddFloat64", "AtomicLoadFloat64")
}

func TestAtomicErrors(t *testing.T) {
	expectTransformError(t, `package main
func main() {
	m := map[string]int{}
	//gompher atomic
	m["k"]++
}
`, "not addressable")

	expectTransformError(t, `package main
func main() {
	s := "x"
	//gompher atomic read
	v := s
	_ = v
}
`, "not supported on type string")

	expectTransformError(t, `package main
type MyInt int
func main() {
	var x MyInt
	//gompher atomic
	x++
}
`, "not supported on type MyInt")
}

// --- Tasks ------------------------------------------------------------------

func TestTaskReceivers(t *testing.T) {
	out := parseAndFormat(t, `package main
func main() {
	//gompher task
	{
		_ = 1
	}
}
`)
	expectContains(t, out, "(*__gompher_rt.TaskScope)(nil).Task(")

	out = parseAndFormat(t, `package main
func main() {
	//gompher parallel
	{
		//gompher task
		{
			_ = 1
		}
	}
}
`)
	expectContains(t, out, "__gmp_t_1.Task(")

	out = parseAndFormat(t, `package main
func main() {
	//gompher taskgroup
	{
		//gompher task
		{
			_ = 1
		}
	}
}
`)
	expectContains(t, out, "__gmp_ts_1.Task(")

	out = parseAndFormat(t, `package main
func main() {
	//gompher taskgroup
	{
		_ = 1
	}
}
`)
	expectContains(t, out, "__gompher_rt.Taskgroup(")
}

func TestTaskIfAndDepend(t *testing.T) {
	out := parseAndFormat(t, `package main
func main() {
	flag := true
	a := make([]int, 2)
	//gompher parallel
	{
		//gompher task if(flag) depend(in:a[0], out:a[1])
		{
			a[0] = a[1]
		}
	}
}
`)
	expectContains(t, out, ".TaskWithDependIf(flag, []__gompher_rt.Dep{", "__gompher_rt.In(&a[0])", "__gompher_rt.Out(&a[1])")
}

func TestTaskloopReceivers(t *testing.T) {
	out := parseAndFormat(t, `package main
func main() {
	//gompher taskloop grainsize(2)
	for i := 0; i < 10; i++ {
		_ = i
	}
}
`)
	expectContains(t, out, "(*__gompher_rt.TaskScope)(nil).Taskloop(", "int(2)")

	out = parseAndFormat(t, `package main
func main() {
	//gompher taskgroup
	{
		//gompher taskloop nogroup
		for i := 0; i < 10; i++ {
			_ = i
		}
	}
}
`)
	expectContains(t, out, "__gmp_ts_1.Taskloop(", "true")
}

// --- Sections ---------------------------------------------------------------

func TestSectionsUnusedPrivateUsesBlank(t *testing.T) {
	out := parseAndFormat(t, `package main
func main() {
	tmp := 0
	_ = tmp
	//gompher parallel
	{
		//gompher sections private(tmp)
		{
			//gompher section
			{
				_ = 1
			}
			//gompher section
			{
				tmp = 2
				_ = tmp
			}
		}
	}
}
`)
	expectContains(t, out, "var tmp int", "_ = tmp")
}

func TestTransformPackageSeparateFileSets(t *testing.T) {
	file1, err := parser.Parse("file1.go", `package main
type Config struct{ Value int }
var shared = 41
`)
	if err != nil {
		t.Fatal(err)
	}
	file2, err := parser.Parse("file2.go", `package main
func main() {
	cfg := Config{Value: 1}
	//gompher parallel private(cfg) firstprivate(shared)
	{
		cfg.Value = shared
	}
	_ = cfg
}
`)
	if err != nil {
		t.Fatal(err)
	}
	if err := TransformPackage([]*parser.ParseResult{file1, file2}); err != nil {
		t.Fatalf("TransformPackage with separate FileSets: %v", err)
	}
	out, err := printer.Format(file2)
	if err != nil {
		t.Fatal(err)
	}
	expectContains(t, string(out), "var cfg Config", "__gmp_fp_1_shared := shared")
}

// --- Multi-file -------------------------------------------------------------

func TestTransformPackageSingleTypeCheck(t *testing.T) {
	fset := token.NewFileSet()
	file1, err := parser.ParseFile(fset, "file1.go", `package main
type Config struct{ Value int }
var shared = 41
`)
	if err != nil {
		t.Fatal(err)
	}
	file2, err := parser.ParseFile(fset, "file2.go", `package main
func main() {
	cfg := Config{Value: 1}
	//gompher parallel private(cfg) firstprivate(shared)
	{
		cfg.Value = shared
	}
	_ = cfg
}
`)
	if err != nil {
		t.Fatal(err)
	}
	if err := TransformPackage([]*parser.ParseResult{file1, file2}); err != nil {
		t.Fatalf("TransformPackage: %v", err)
	}
	out, err := printer.Format(file2)
	if err != nil {
		t.Fatal(err)
	}
	expectContains(t, string(out), "var cfg Config", "__gmp_fp_1_shared := shared")
}
