package transformer

import (
	"fmt"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/gomphermp/gomphermp/internal/parser"
	"github.com/gomphermp/gomphermp/internal/printer"
)

// runSource compiles and runs one transformed package with the race detector
// and returns its trimmed stdout.
func runSource(t *testing.T, files map[string]string) string {
	t.Helper()
	return runProgram(t, files, false)
}

// runPackage is runSource for a multi-file package, using TransformPackage so
// declarations in sibling files resolve.
func runPackage(t *testing.T, files map[string]string) string {
	t.Helper()
	return runProgram(t, files, true)
}

func runProgram(t *testing.T, files map[string]string, packageMode bool) string {
	t.Helper()

	repoRoot, err := repositoryRoot()
	if err != nil {
		t.Fatalf("repository root: %v", err)
	}
	// Running inside the module lets `go run` resolve the local runtime package
	// without a synthetic go.mod/replace. The directory is removed when the test
	// ends and never becomes part of the source tree.
	dir, err := os.MkdirTemp(filepath.Join(repoRoot, "internal", "transformer"), "e2e-*")
	if err != nil {
		t.Fatalf("temp program dir: %v", err)
	}
	defer os.RemoveAll(dir)

	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)

	fset := token.NewFileSet()
	results := make([]*parser.ParseResult, 0, len(names))
	for _, name := range names {
		result, err := parser.ParseFile(fset, name, files[name])
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		results = append(results, result)
	}

	if packageMode {
		if err := TransformPackage(results); err != nil {
			t.Fatalf("transform package: %v", err)
		}
	} else {
		if _, err := Transform(results[0]); err != nil {
			t.Fatalf("transform: %v", err)
		}
	}

	for i, result := range results {
		if err := printer.Print(result, filepath.Join(dir, names[i])); err != nil {
			t.Fatalf("print %s: %v", names[i], err)
		}
	}

	cmd := exec.Command("go", "run", "-race", ".")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GO111MODULE=on")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go run -race failed: %v\n%s", err, out)
	}
	return strings.TrimSpace(string(out))
}

func repositoryRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("go.mod not found above %s", dir)
		}
		dir = parent
	}
}

func TestE2EParallelIfNested(t *testing.T) {
	src := `package main

import (
	"fmt"
	"sync"
)

func main() {
	var mu sync.Mutex
	count := 0
	//gompher parallel num_threads(2)
	{
		mu.Lock()
		count++
		mu.Unlock()
	}
	fmt.Println("a", count)

	sequential := 0
	//gompher parallel num_threads(4) if(false)
	{
		mu.Lock()
		sequential++
		mu.Unlock()
	}
	fmt.Println("b", sequential)

	parallel := 0
	//gompher parallel num_threads(4) if(true)
	{
		mu.Lock()
		parallel++
		mu.Unlock()
	}
	fmt.Println("c", parallel)

	nested := 0
	//gompher parallel num_threads(2)
	{
		//gompher parallel num_threads(8)
		{
			mu.Lock()
			nested++
			mu.Unlock()
		}
	}
	fmt.Println("d", nested)
}
`
	got := runSource(t, map[string]string{"main.go": src})
	want := "a 2\nb 1\nc 4\nd 2"
	if got != want {
		t.Fatalf("stdout mismatch\ngot:\n%s\nwant:\n%s", got, want)
	}
}

func TestE2EParallelForSchedules(t *testing.T) {
	src := `package main

import "fmt"

func main() {
	staticSum := 0
	//gompher parallel for reduction(+:staticSum) schedule(static)
	for i := 0; i < 100; i++ {
		staticSum += i
	}
	fmt.Println("static", staticSum)

	chunkSum := 0
	//gompher parallel for reduction(+:chunkSum) schedule(static, 4)
	for i := 0; i < 100; i++ {
		chunkSum += i
	}
	fmt.Println("chunk", chunkSum)

	dynamicSum := 0
	//gompher parallel for reduction(+:dynamicSum) schedule(dynamic, 3)
	for i := 0; i < 100; i++ {
		dynamicSum += i
	}
	fmt.Println("dynamic", dynamicSum)

	guidedSum := 0
	//gompher parallel for reduction(+:guidedSum) schedule(guided, 2)
	for i := 0; i < 100; i++ {
		guidedSum += i
	}
	fmt.Println("guided", guidedSum)
}
`
	got := runSource(t, map[string]string{"main.go": src})
	want := "static 4950\nchunk 4950\ndynamic 4950\nguided 4950"
	if got != want {
		t.Fatalf("stdout mismatch\ngot:\n%s\nwant:\n%s", got, want)
	}
}

func TestE2ELoopBounds(t *testing.T) {
	src := `package main

import "fmt"

func main() {
	a := 3
	n := 20
	stride := 0
	//gompher parallel for reduction(+:stride) schedule(static)
	for i := a + 1; i < n; i += 2 {
		stride += i
	}
	fmt.Println("stride", stride)

	down := 0
	//gompher parallel for reduction(+:down) schedule(static, 3)
	for i := n - 1; i >= 0; i-- {
		down += i
	}
	fmt.Println("down", down)

	var wide int64
	//gompher parallel for reduction(+:wide) schedule(dynamic, 2)
	for i := int64(0); i < 10; i++ {
		wide += i
	}
	fmt.Println("wide", wide)

	inclusive := 0
	//gompher parallel for reduction(+:inclusive) schedule(static, 2)
	for i := 1; i <= 10; i++ {
		inclusive += i
	}
	fmt.Println("inclusive", inclusive)

	exclusiveDown := 0
	//gompher parallel for reduction(+:exclusiveDown) schedule(dynamic, 2)
	for i := 10; i > 0; i-- {
		exclusiveDown += i
	}
	fmt.Println("exclusiveDown", exclusiveDown)

	var empty uint
	//gompher parallel for
	for i := uint(10); i < 5; i++ {
		empty++
	}
	fmt.Println("empty", empty)
}
`
	got := runSource(t, map[string]string{"main.go": src})
	want := "stride 88\ndown 190\nwide 45\ninclusive 55\nexclusiveDown 55\nempty 0"
	if got != want {
		t.Fatalf("stdout mismatch\ngot:\n%s\nwant:\n%s", got, want)
	}
}

func TestE2ERange(t *testing.T) {
	src := `package main

import "fmt"

func main() {
	values := []int{1, 2, 3, 4}
	sum := 0
	//gompher parallel for reduction(+:sum) schedule(static)
	for i, v := range values {
		sum += i * v
	}
	fmt.Println("slice", sum)

	integers := 0
	//gompher parallel for reduction(+:integers) schedule(dynamic, 2)
	for i := range 10 {
		integers += i
	}
	fmt.Println("int", integers)
}
`
	got := runSource(t, map[string]string{"main.go": src})
	want := "slice 20\nint 45"
	if got != want {
		t.Fatalf("stdout mismatch\ngot:\n%s\nwant:\n%s", got, want)
	}
}

func TestE2EReductions(t *testing.T) {
	src := `package main

import "fmt"

func main() {
	add := 0
	//gompher parallel for reduction(+:add) schedule(static, 3)
	for i := 0; i < 10; i++ {
		add += i + 1
	}
	fmt.Println("add", add)

	sub := 0
	//gompher parallel for reduction(-:sub) schedule(static, 3)
	for i := 0; i < 10; i++ {
		sub -= i + 1
	}
	fmt.Println("sub", sub)

	mul := 1
	//gompher parallel for reduction(*:mul) schedule(static, 2)
	for i := 1; i <= 5; i++ {
		mul *= i
	}
	fmt.Println("mul", mul)

	and := ^0
	//gompher parallel for reduction(&:and) schedule(static, 3)
	for i := 0; i < 8; i++ {
		and &= 0xF0 | i
	}
	fmt.Println("and", and)

	or := 0
	//gompher parallel for reduction(|:or) schedule(static, 3)
	for i := 0; i < 8; i++ {
		or |= i
	}
	fmt.Println("or", or)

	xor := 0
	//gompher parallel for reduction(^:xor) schedule(static, 2)
	for i := 1; i <= 4; i++ {
		xor ^= i
	}
	fmt.Println("xor", xor)

	andBool := true
	//gompher parallel for reduction(&&:andBool) schedule(static, 3)
	for i := 0; i < 8; i++ {
		andBool = andBool && true
	}
	fmt.Println("andbool", andBool)

	orBool := false
	//gompher parallel for reduction(||:orBool) schedule(static, 3)
	for i := 0; i < 8; i++ {
		orBool = orBool || (i == 3)
	}
	fmt.Println("orbool", orBool)

	maxv := 0
	//gompher parallel for reduction(max:maxv) schedule(static, 3)
	for i := 0; i < 10; i++ {
		if i > maxv {
			maxv = i
		}
	}
	fmt.Println("max", maxv)

	minv := 100
	//gompher parallel for reduction(min:minv) schedule(static, 3)
	for i := 0; i < 10; i++ {
		if i < minv {
			minv = i
		}
	}
	fmt.Println("min", minv)
}
`
	got := runSource(t, map[string]string{"main.go": src})
	want := "add 55\nsub -55\nmul 120\nand 240\nor 7\nxor 4\nandbool true\norbool true\nmax 9\nmin 0"
	if got != want {
		t.Fatalf("stdout mismatch\ngot:\n%s\nwant:\n%s", got, want)
	}
}

func TestE2EBareForInsideParallel(t *testing.T) {
	src := `package main

import "fmt"

func main() {
	sum := 0
	prod := 1
	last := -1
	first := 0
	nowaitA := 0
	nowaitB := 0
	var snapshot int

	//gompher parallel num_threads(4) firstprivate(first)
	{
		//gompher for reduction(+:sum) schedule(static)
		for i := 0; i < 100; i++ {
			sum += i
		}

		//gompher single
		{
			snapshot = sum
		}

		//gompher for lastprivate(last) schedule(dynamic, 3)
		for i := 0; i < 10; i++ {
			last = i
		}

		//gompher for reduction(*:prod) schedule(dynamic, 2) nowait
		for i := 1; i <= 5; i++ {
			prod *= i
		}

		//gompher for reduction(+:nowaitA) schedule(dynamic, 2) nowait
		for i := 0; i < 20; i++ {
			nowaitA += i
		}

		//gompher for reduction(+:nowaitB) schedule(dynamic, 3) nowait
		for i := 0; i < 20; i++ {
			nowaitB += i
		}

		//gompher barrier
	}

	fmt.Println("sum", snapshot)
	fmt.Println("last", last)
	fmt.Println("prod", prod)
	fmt.Println("nowait", nowaitA, nowaitB)
}
`
	got := runSource(t, map[string]string{"main.go": src})
	want := "sum 4950\nlast 9\nprod 120\nnowait 190 190"
	if got != want {
		t.Fatalf("stdout mismatch\ngot:\n%s\nwant:\n%s", got, want)
	}
}

func TestE2ESections(t *testing.T) {
	src := `package main

import "fmt"

func main() {
	sum := 0
	last := 0
	base := 7
	tmp := 0
	_ = tmp

	//gompher parallel num_threads(3)
	{
		//gompher sections reduction(+:sum) lastprivate(last) firstprivate(base) private(tmp)
		{
			//gompher section
			{
				_ = base
				sum += 1
			}
			//gompher section
			{
				tmp = base + 1
				sum += tmp
				last = 10
			}
			//gompher section
			{
				sum += 3
				last = 42
			}
		}
	}
	fmt.Println("sum", sum)
	fmt.Println("last", last)

	parallelSum := 0
	//gompher parallel sections num_threads(3) reduction(+:parallelSum)
	{
		//gompher section
		{
			parallelSum += 1
		}
		//gompher section
		{
			parallelSum += 2
		}
		//gompher section
		{
			parallelSum += 3
		}
	}
	fmt.Println("parallel", parallelSum)
}
`
	got := runSource(t, map[string]string{"main.go": src})
	want := "sum 12\nlast 42\nparallel 6"
	if got != want {
		t.Fatalf("stdout mismatch\ngot:\n%s\nwant:\n%s", got, want)
	}
}

func TestE2ESingleMasterBarrierCritical(t *testing.T) {
	src := `package main

import (
	"fmt"
	"sync"
)

func main() {
	var mu sync.Mutex
	singleCount := 0
	masterCount := 0
	named := 0
	anonymous := 0
	reduced := 0

	//gompher parallel num_threads(4)
	{
		//gompher single
		{
			singleCount++
		}
		//gompher master
		{
			masterCount++
		}
		//gompher barrier

		//gompher critical(lockA)
		{
			named++
		}
		//gompher critical
		{
			anonymous++
		}
	}

	//gompher parallel for reduction(+:reduced) schedule(static, 2)
	for i := 0; i < 10; i++ {
		reduced += i
	}
	mu.Lock()
	snapshot := reduced
	mu.Unlock()

	fmt.Println("single", singleCount)
	fmt.Println("master", masterCount)
	fmt.Println("named", named)
	fmt.Println("anon", anonymous)
	fmt.Println("reduced", snapshot)
}
`
	got := runSource(t, map[string]string{"main.go": src})
	want := "single 1\nmaster 1\nnamed 4\nanon 4\nreduced 45"
	if got != want {
		t.Fatalf("stdout mismatch\ngot:\n%s\nwant:\n%s", got, want)
	}
}

func TestE2ENestedBarrierAndTaskwait(t *testing.T) {
	src := `package main

import (
	"fmt"
	"sync"
)

func main() {
	var tmp int
	total := 0
	var mu sync.Mutex

	//gompher parallel num_threads(2) private(tmp)
	{
		tmp = 1
		//gompher barrier
		tmp++
		v := 4
		//gompher task firstprivate(v)
		{
			//gompher taskwait
			mu.Lock()
			total += v
			mu.Unlock()
		}
		//gompher taskwait

		//gompher barrier
	}

	fmt.Println("tmp", tmp)
	fmt.Println("total", total)
}
`
	got := runSource(t, map[string]string{"main.go": src})
	want := "tmp 0\ntotal 8"
	if got != want {
		t.Fatalf("stdout mismatch\ngot:\n%s\nwant:\n%s", got, want)
	}
}

func TestE2EUserRuntimeImport(t *testing.T) {
	src := `package main

import (
	"fmt"
	"runtime"
)

func main() {
	n := 0
	//gompher parallel for reduction(+:n) schedule(static, 2)
	for i := 0; i < 10; i++ {
		n += i
	}
	fmt.Println("numcpu>", runtime.NumCPU() > 0)
	fmt.Println("n", n)
}
`
	got := runSource(t, map[string]string{"main.go": src})
	want := "numcpu> true\nn 45"
	if got != want {
		t.Fatalf("stdout mismatch\ngot:\n%s\nwant:\n%s", got, want)
	}
}

func TestE2ERepeatedHygienicNames(t *testing.T) {
	src := `package main

import "fmt"

func main() {
	x := 5
	lp := 0
	red := 0

	//gompher parallel num_threads(2)
	{
		//gompher for firstprivate(x) reduction(+:red) lastprivate(lp) schedule(static, 2)
		for i := 0; i < 4; i++ {
			red += x
			lp = i
		}
		//gompher for firstprivate(x) reduction(+:red) lastprivate(lp) schedule(dynamic, 1)
		for i := 10; i < 14; i++ {
			red += x
			lp = i
		}
	}

	fmt.Println("red", red)
	fmt.Println("lp", lp)
}
`
	got := runSource(t, map[string]string{"main.go": src})
	want := "red 40\nlp 13"
	if got != want {
		t.Fatalf("stdout mismatch\ngot:\n%s\nwant:\n%s", got, want)
	}
}

func TestE2EAtomicTypes(t *testing.T) {
	src := `package main

import "fmt"

func main() {
	x := 10
	//gompher atomic
	x++
	//gompher atomic
	x += 5
	//gompher atomic
	x -= 3
	//gompher atomic
	x *= 2
	//gompher atomic read
	y := x
	//gompher atomic write
	x = 100
	fmt.Println("int", y, x)

	var x64 int64 = 10
	//gompher atomic
	x64++
	//gompher atomic
	x64 += 5
	//gompher atomic read
	y64 := x64
	//gompher atomic write
	x64 = 7
	fmt.Println("int64", y64, x64)

	var u64 uint64 = 10
	//gompher atomic
	u64++
	//gompher atomic
	u64 += 5
	//gompher atomic
	u64--
	//gompher atomic read
	uy := u64
	//gompher atomic write
	u64 = 1
	fmt.Println("uint64", uy, u64)

	f := 1.5
	//gompher atomic
	f += 2.5
	//gompher atomic
	f *= 2
	//gompher atomic
	f -= 1
	//gompher atomic
	f++
	//gompher atomic read
	fy := f
	//gompher atomic write
	f = 9.5
	fmt.Println("float64", fy, f)

	arr := []int{1}
	//gompher atomic
	arr[0]++
	fmt.Println("slice", arr[0])

	p := &x
	//gompher atomic write
	*p = 5
	fmt.Println("pointer", x)

	counter := 0
	//gompher parallel num_threads(4)
	{
		for i := 0; i < 1000; i++ {
			//gompher atomic
			counter++
		}
	}
	fmt.Println("counter", counter)
}
`
	got := runSource(t, map[string]string{"main.go": src})
	want := "int 26 100\nint64 16 7\nuint64 15 1\nfloat64 8 9.5\nslice 2\npointer 5\ncounter 4000"
	if got != want {
		t.Fatalf("stdout mismatch\ngot:\n%s\nwant:\n%s", got, want)
	}
}

func TestE2ETasksAndTaskloop(t *testing.T) {
	src := `package main

import (
	"fmt"
	"sync"
)

func main() {
	var mu sync.Mutex
	group := 0
	nested := 0
	taskloopSum := 0
	noGroupSum := 0
	topSum := 0
	deps := 0

	//gompher parallel num_threads(2)
	{
		//gompher single
		{
			//gompher taskgroup
			{
				//gompher task
				{
					mu.Lock()
					group += 1
					mu.Unlock()
				}
				//gompher task
				{
					mu.Lock()
					group += 2
					mu.Unlock()
				}
			}
			//gompher taskgroup
			{
				//gompher task
				{
					//gompher taskgroup
					{
						//gompher task
						{
							mu.Lock()
							nested++
							mu.Unlock()
						}
					}
				}
			}
		}
		//gompher single
		{
			//gompher taskloop reduction(+:taskloopSum) grainsize(2)
			for i := 0; i < 10; i++ {
				taskloopSum += i
			}
		}
		//gompher single
		{
			//gompher taskgroup
			{
				//gompher taskloop reduction(+:noGroupSum) grainsize(3) nogroup
				for i := 0; i < 10; i++ {
					noGroupSum += i
				}
			}
		}
	}

	a := make([]int, 4)
	for i := range a {
		a[i] = i
	}
	//gompher taskloop reduction(+:topSum) grainsize(2)
	for i := 0; i < 10; i++ {
		topSum += i
	}
	//gompher taskgroup
	{
		//gompher task depend(out:a[0])
		{
			a[0] = 10
		}
		//gompher task depend(in:a[0])
		{
			mu.Lock()
			deps += a[0]
			mu.Unlock()
		}
		//gompher task depend(inout:a[0])
		{
			a[0]++
		}
		//gompher task depend(in:a[0])
		{
			mu.Lock()
			deps += a[0]
			mu.Unlock()
		}
	}

	b := make([]int, 2)
	//gompher taskgroup
	{
		//gompher task depend(inout:b[1])
		{
			b[1]++
		}
		//gompher task depend(inout:b[1])
		{
			b[1]++
		}
	}

	c := make([]int, 4)
	//gompher taskgroup
	{
		for i := 0; i < 4; i++ {
			//gompher task depend(out:c[i])
			{
				c[i] = i * 2
			}
		}
	}

	fmt.Println("group", group)
	fmt.Println("nested", nested)
	fmt.Println("taskloop", taskloopSum)
	fmt.Println("nogroup", noGroupSum)
	fmt.Println("topsum", topSum)
	fmt.Println("deps", deps, a[0])
	fmt.Println("overlap", b[1])
	fmt.Println("dynamic", c[0], c[1], c[2], c[3])
}
`
	got := runSource(t, map[string]string{"main.go": src})
	want := "group 3\nnested 1\ntaskloop 45\nnogroup 45\ntopsum 45\ndeps 21 11\noverlap 2\ndynamic 0 2 4 6"
	if got != want {
		t.Fatalf("stdout mismatch\ngot:\n%s\nwant:\n%s", got, want)
	}
}

func TestE2EDirectivesInSwitch(t *testing.T) {
	src := `package main

import "fmt"

func main() {
	x := 3
	total := 0
	switch x {
	case 3:
		//gompher parallel for reduction(+:total) schedule(static, 2)
		for i := 0; i < 10; i++ {
			total += i
		}
	default:
		total = -1
	}
	fmt.Println("switch", total)

	sum := 0
	//gompher parallel num_threads(2)
	{
		switch {
		case true:
			//gompher critical
			{
				sum++
			}
			//gompher barrier

			//gompher critical
			{
				sum++
			}
		}
	}
	fmt.Println("case", sum)
}
`
	got := runSource(t, map[string]string{"main.go": src})
	want := "switch 45\ncase 4"
	if got != want {
		t.Fatalf("stdout mismatch\ngot:\n%s\nwant:\n%s", got, want)
	}
}

func TestE2ENamedTypeAndLatePackageVar(t *testing.T) {
	src := `package main

import "fmt"

type Point struct {
	X int
	Y int
}

func helper() {
	later := 99
	_ = later
}

func main() {
	var s Point
	//gompher parallel num_threads(2) private(s) firstprivate(later)
	{
		s.X = later
		s.Y = 2
	}
	fmt.Println("s", s.X, s.Y)
	fmt.Println("later", later)
}
var later = 7
`
	got := runSource(t, map[string]string{"main.go": src})
	want := "s 0 0\nlater 7"
	if got != want {
		t.Fatalf("stdout mismatch\ngot:\n%s\nwant:\n%s", got, want)
	}
}

func TestE2ETransformPackageAcrossFiles(t *testing.T) {
	file1 := `package main

type Config struct {
	Value int
}

var shared = 41

func helper() int {
	return shared + 1
}
`
	file2 := `package main

import "fmt"

func main() {
	cfg := Config{Value: 1}
	//gompher parallel num_threads(2) private(cfg) firstprivate(shared)
	{
		cfg.Value = shared
	}
	fmt.Println("cfg", cfg.Value)
	fmt.Println("shared", shared)
	fmt.Println("helper", helper())
}
`
	got := runPackage(t, map[string]string{"file1.go": file1, "file2.go": file2})
	want := "cfg 1\nshared 41\nhelper 42"
	if got != want {
		t.Fatalf("stdout mismatch\ngot:\n%s\nwant:\n%s", got, want)
	}
}

func TestE2ETransformPackageReductionsInTwoFiles(t *testing.T) {
	file1 := `package main

func fileOneSum() int {
	sum := 0
	//gompher parallel for reduction(+:sum) schedule(static, 2)
	for i := 0; i < 10; i++ {
		sum += i
	}
	return sum
}
`
	file2 := `package main

import "fmt"

func main() {
	sum := 0
	//gompher parallel for reduction(+:sum) schedule(static, 2)
	for i := 0; i < 10; i++ {
		sum += i
	}
	fmt.Println(sum, fileOneSum())
}
`
	got := runPackage(t, map[string]string{"file1.go": file1, "file2.go": file2})
	want := "45 45"
	if got != want {
		t.Fatalf("stdout mismatch\ngot:\n%s\nwant:\n%s", got, want)
	}
}
