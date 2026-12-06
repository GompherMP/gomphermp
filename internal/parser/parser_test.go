package parser

import (
	"go/ast"
	"go/token"
	"strings"
	"testing"
)

func newFileSet(t *testing.T) *token.FileSet {
	t.Helper()
	return token.NewFileSet()
}

// =============================================================================
// Clause parsing - extractClauses() in isolation
// =============================================================================

func mustOneClause(t *testing.T, text string) Clause {
	t.Helper()
	clauses, err := extractClauses(text)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(clauses) != 1 {
		t.Fatalf("expected 1 clause, got %d", len(clauses))
	}
	return clauses[0]
}

func TestExtractClauses_Private(t *testing.T) {
	c, ok := mustOneClause(t, "private(x, y)").(PrivateClause)
	if !ok {
		t.Fatalf("expected PrivateClause")
	}
	if len(c.Vars) != 2 || c.Vars[0] != "x" || c.Vars[1] != "y" {
		t.Errorf("incorrect vars: %v", c.Vars)
	}
}

func TestExtractClauses_Tabs(t *testing.T) {
	c, ok := mustOneClause(t, "private(\tx,\ty\t)").(PrivateClause)
	if !ok {
		t.Fatalf("expected PrivateClause")
	}
	if len(c.Vars) != 2 || c.Vars[0] != "x" || c.Vars[1] != "y" {
		t.Errorf("incorrect vars: %v", c.Vars)
	}

	clauses, err := extractClauses("private(x)\t\tshared(y)")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(clauses) != 2 {
		t.Fatalf("expected 2 clauses, got %d", len(clauses))
	}
}

func TestExtractClauses_FirstLastShared(t *testing.T) {
	if c, ok := mustOneClause(t, "firstprivate(base)").(FirstPrivateClause); !ok || c.Vars[0] != "base" {
		t.Fatalf("firstprivate parse failed")
	}
	if c, ok := mustOneClause(t, "lastprivate(last)").(LastPrivateClause); !ok || c.Vars[0] != "last" {
		t.Fatalf("lastprivate parse failed")
	}
	if c, ok := mustOneClause(t, "shared(global, contador)").(SharedClause); !ok || len(c.Vars) != 2 {
		t.Fatalf("shared parse failed")
	}
}

func TestExtractClauses_ReductionOperators(t *testing.T) {
	for _, op := range []string{"+", "-", "*", "&", "|", "^", "&&", "||", "max", "min"} {
		c, ok := mustOneClause(t, "reduction("+op+": result)").(ReductionClause)
		if !ok {
			t.Fatalf("expected ReductionClause for %q", op)
		}
		if c.Operator != op {
			t.Errorf("operator %q: got %q", op, c.Operator)
		}
		if len(c.Vars) != 1 || c.Vars[0] != "result" {
			t.Errorf("operator %q: incorrect vars %v", op, c.Vars)
		}
	}
}

func TestExtractClauses_ReductionInvalidOperator(t *testing.T) {
	if _, err := extractClauses("reduction(**): x)"); err == nil {
		t.Fatal("expected error for unsupported operator")
	}
	if _, err := extractClauses("reduction(x)"); err == nil {
		t.Fatal("expected error for missing colon")
	}
}

func TestExtractClauses_ScheduleKinds(t *testing.T) {
	for _, kind := range []string{"static", "dynamic", "guided"} {
		c, ok := mustOneClause(t, "schedule("+kind+")").(ScheduleClause)
		if !ok {
			t.Fatalf("expected ScheduleClause for %q", kind)
		}
		if c.Kind != kind {
			t.Errorf("kind: got %q", c.Kind)
		}
		if c.ChunkSize != "" || c.ChunkExpr != nil {
			t.Errorf("expected no chunk for %q, got %q", kind, c.ChunkSize)
		}
	}
}

func TestExtractClauses_ScheduleChunkExpressions(t *testing.T) {
	cases := []string{
		"10",
		"len(a)/2",
		"(n + 1) / 2",
		"runtime.NumCPU() / 2",
	}
	for _, chunk := range cases {
		c, ok := mustOneClause(t, "schedule(dynamic, "+chunk+")").(ScheduleClause)
		if !ok {
			t.Fatalf("expected ScheduleClause for chunk %q", chunk)
		}
		if c.Kind != "dynamic" {
			t.Errorf("incorrect kind: %q", c.Kind)
		}
		if c.ChunkSize != chunk {
			t.Errorf("chunk: got %q want %q", c.ChunkSize, chunk)
		}
		if c.ChunkExpr == nil {
			t.Errorf("chunk %q: expected parsed expression", chunk)
		}
	}
}

func TestExtractClauses_ScheduleInvalid(t *testing.T) {
	for _, bad := range []string{
		"schedule(auto)",
		"schedule(static, )",
		"schedule(static, 10 +)",
		"schedule(static, 1, 2)",
		"schedule(static",
	} {
		if _, err := extractClauses(bad); err == nil {
			t.Errorf("expected error for %q", bad)
		}
	}
}

func TestExtractClauses_Depend(t *testing.T) {
	c, ok := mustOneClause(t, "depend(in:x, y)").(DependClause)
	if !ok {
		t.Fatalf("expected DependClause")
	}
	if c.Type != "in" {
		t.Errorf("incorrect type: %q", c.Type)
	}
	if len(c.Vars) != 2 || c.Vars[0] != "x" || c.Vars[1] != "y" {
		t.Errorf("incorrect vars: %v", c.Vars)
	}
	if len(c.Exprs) != 2 {
		t.Errorf("expected 2 parsed expressions, got %d", len(c.Exprs))
	}
}

func TestExtractClauses_DependExpressions(t *testing.T) {
	c, ok := mustOneClause(t, "depend(in: a[i], s.field, *p, b[i+1])").(DependClause)
	if !ok {
		t.Fatalf("expected DependClause")
	}
	if c.Type != "in" {
		t.Errorf("incorrect type: %q", c.Type)
	}
	want := []string{"a[i]", "s.field", "*p", "b[i+1]"}
	if len(c.Vars) != len(want) {
		t.Fatalf("vars: got %v", c.Vars)
	}
	for i := range want {
		if c.Vars[i] != want[i] {
			t.Errorf("var %d: got %q want %q", i, c.Vars[i], want[i])
		}
	}
	if len(c.Exprs) != len(want) {
		t.Fatalf("exprs: got %d", len(c.Exprs))
	}
	if _, ok := c.Exprs[0].(*ast.IndexExpr); !ok {
		t.Errorf("expr 0: expected *ast.IndexExpr, got %T", c.Exprs[0])
	}
	if _, ok := c.Exprs[1].(*ast.SelectorExpr); !ok {
		t.Errorf("expr 1: expected *ast.SelectorExpr, got %T", c.Exprs[1])
	}
	if _, ok := c.Exprs[2].(*ast.StarExpr); !ok {
		t.Errorf("expr 2: expected *ast.StarExpr, got %T", c.Exprs[2])
	}
}

func TestExtractClauses_DependMultipleTypes(t *testing.T) {
	clauses, err := extractClauses("depend(in: a[i], out: b[i+1], inout: s.field)")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(clauses) != 3 {
		t.Fatalf("expected 3 depend clauses, got %d", len(clauses))
	}
	wantTypes := []string{"in", "out", "inout"}
	for i, want := range wantTypes {
		c, ok := clauses[i].(DependClause)
		if !ok {
			t.Fatalf("clause %d: expected DependClause", i)
		}
		if c.Type != want {
			t.Errorf("clause %d: type %q want %q", i, c.Type, want)
		}
	}
}

func TestExtractClauses_DependInvalid(t *testing.T) {
	for _, bad := range []string{
		"depend(in: )",
		"depend(x)",
		"depend(in: 1 +)",
		"depend(inside: x)",
		"depend(in: x, )",
	} {
		if _, err := extractClauses(bad); err == nil {
			t.Errorf("expected error for %q", bad)
		}
	}
}

func TestExtractClauses_Grainsize(t *testing.T) {
	c, ok := mustOneClause(t, "grainsize((n + 1) / 2)").(GrainsizeClause)
	if !ok {
		t.Fatalf("expected GrainsizeClause")
	}
	if c.Size != "(n + 1) / 2" {
		t.Errorf("size: got %q", c.Size)
	}
	if c.Expr == nil {
		t.Errorf("expected parsed expression")
	}
	if _, err := extractClauses("grainsize()"); err == nil {
		t.Error("expected error for empty grainsize")
	}
}

func TestExtractClauses_NumThreads(t *testing.T) {
	c, ok := mustOneClause(t, "num_threads(runtime.NumCPU())").(NumThreadsClause)
	if !ok {
		t.Fatalf("expected NumThreadsClause")
	}
	if c.Raw != "runtime.NumCPU()" {
		t.Errorf("raw: got %q", c.Raw)
	}
	if c.Expr == nil {
		t.Errorf("expected parsed expression")
	}
}

func TestExtractClauses_If(t *testing.T) {
	c, ok := mustOneClause(t, "if(n > 1000 && (a || b))").(IfClause)
	if !ok {
		t.Fatalf("expected IfClause")
	}
	if c.Raw != "n > 1000 && (a || b)" {
		t.Errorf("raw: got %q", c.Raw)
	}
	if _, ok := c.Expr.(*ast.BinaryExpr); !ok {
		t.Errorf("expected *ast.BinaryExpr, got %T", c.Expr)
	}
	if _, err := extractClauses("if()"); err == nil {
		t.Error("expected error for empty if")
	}
	if _, err := extractClauses("if(a &&)"); err == nil {
		t.Error("expected error for malformed if expression")
	}
}

func TestExtractClauses_NowaitNogroup(t *testing.T) {
	if _, ok := mustOneClause(t, "nowait").(NowaitClause); !ok {
		t.Fatalf("expected NowaitClause")
	}
	if _, ok := mustOneClause(t, "nogroup").(NogroupClause); !ok {
		t.Fatalf("expected NogroupClause")
	}
	if _, err := extractClauses("nowait()"); err == nil {
		t.Error("expected error for nowait()")
	}
	if _, err := extractClauses("nogroup(x)"); err == nil {
		t.Error("expected error for nogroup(x)")
	}
}

func TestExtractClauses_Multiple(t *testing.T) {
	clauses, err := extractClauses("schedule(static, 10) private(x, y)")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(clauses) != 2 {
		t.Fatalf("expected 2 clauses, got %d", len(clauses))
	}
	if _, ok := clauses[0].(ScheduleClause); !ok {
		t.Errorf("first clause should be ScheduleClause, got %T", clauses[0])
	}
	if _, ok := clauses[1].(PrivateClause); !ok {
		t.Errorf("second clause should be PrivateClause, got %T", clauses[1])
	}
}

func TestExtractClauses_Empty(t *testing.T) {
	clauses, err := extractClauses("")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(clauses) != 0 {
		t.Errorf("expected 0 clauses, got %d", len(clauses))
	}
}

func TestExtractClauses_Unknown(t *testing.T) {
	if _, err := extractClauses("unknownclause(x)"); err == nil {
		t.Fatal("expected error for unknown clause")
	}
}

func TestExtractClauses_MissingParentheses(t *testing.T) {
	for _, bad := range []string{
		"private",
		"private x",
		"schedule",
		"if x",
		"depend(in)",
		"depend(x, in: y)",
		"private(x",
	} {
		if _, err := extractClauses(bad); err == nil {
			t.Errorf("expected error for %q", bad)
		}
	}
}

func TestExtractClauses_ClauseFollowedByClause(t *testing.T) {
	for _, good := range []string{
		"nowait private(x)",
		"nogroup private(x)",
		"private(x)\tif(y)",
		"schedule(static, 2+3) shared(z)",
	} {
		if _, err := extractClauses(good); err != nil {
			t.Errorf("%q: unexpected error: %v", good, err)
		}
	}
}

func TestExtractClauses_EmptyVarLists(t *testing.T) {
	for _, bad := range []string{
		"private()",
		"private(,)",
		"private(x, )",
		"private( , x)",
		"firstprivate()",
		"shared(  )",
		"reduction(+: )",
	} {
		if _, err := extractClauses(bad); err == nil {
			t.Errorf("expected error for %q", bad)
		}
	}
}

func TestExtractClauses_InvalidVarNames(t *testing.T) {
	for _, bad := range []string{
		"private(123)",
		"private(x, 4a)",
		"private(for)",
		"private(_)",
		"private(a.b)",
		"shared(x, y-z)",
	} {
		if _, err := extractClauses(bad); err == nil {
			t.Errorf("expected error for %q", bad)
		}
	}
}

func TestExtractClauses_DuplicateSingleClauses(t *testing.T) {
	for _, bad := range []string{
		"schedule(static) schedule(dynamic)",
		"grainsize(1) grainsize(2)",
		"num_threads(1) num_threads(2)",
		"if(a) if(b)",
		"nowait nowait",
		"nogroup nogroup",
	} {
		if _, err := extractClauses(bad); err == nil {
			t.Errorf("expected duplicate-clause error for %q", bad)
		}
	}
}

// =============================================================================
// Directive parsing - parseDirectiveText() in isolation
// =============================================================================

func TestParseDirectiveText_Parallel(t *testing.T) {
	dir, err := parseDirectiveText("parallel shared(global) private(local)", 0, 1)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	d, ok := dir.(ParallelDirective)
	if !ok {
		t.Fatalf("expected ParallelDirective, got %T", dir)
	}
	if len(d.Clauses) != 2 {
		t.Errorf("expected 2 clauses, got %d", len(d.Clauses))
	}
}

func TestParseDirectiveText_TabsAndSpaces(t *testing.T) {
	dir, err := parseDirectiveText("parallel\tfor\tschedule(dynamic,\t4)", 0, 1)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	d, ok := dir.(ParallelForDirective)
	if !ok {
		t.Fatalf("expected ParallelForDirective, got %T", dir)
	}
	if len(d.Clauses) != 1 {
		t.Fatalf("expected 1 clause, got %d", len(d.Clauses))
	}
	sched, ok := d.Clauses[0].(ScheduleClause)
	if !ok {
		t.Fatalf("expected ScheduleClause, got %T", d.Clauses[0])
	}
	if sched.Kind != "dynamic" || sched.ChunkSize != "4" {
		t.Errorf("incorrect schedule: %+v", sched)
	}
}

func TestParseDirectiveText_For(t *testing.T) {
	dir, err := parseDirectiveText("for private(i)", 0, 1)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if _, ok := dir.(ForDirective); !ok {
		t.Fatalf("expected ForDirective, got %T", dir)
	}
}

func TestParseDirectiveText_Single(t *testing.T) {
	dir, err := parseDirectiveText("single firstprivate(x) nowait", 0, 1)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	d, ok := dir.(SingleDirective)
	if !ok {
		t.Fatalf("expected SingleDirective, got %T", dir)
	}
	if len(d.Clauses) != 2 {
		t.Errorf("expected 2 clauses, got %d", len(d.Clauses))
	}
}

func TestParseDirectiveText_PointDirectives(t *testing.T) {
	if _, err := parseDirectiveText("barrier", 0, 1); err != nil {
		t.Fatalf("barrier: %v", err)
	}
	if _, err := parseDirectiveText("taskwait", 0, 1); err != nil {
		t.Fatalf("taskwait: %v", err)
	}
	if _, err := parseDirectiveText("taskgroup", 0, 1); err != nil {
		t.Fatalf("taskgroup: %v", err)
	}
}

func TestParseDirectiveText_Critical(t *testing.T) {
	anonymous, err := parseDirectiveText("critical", 0, 1)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if d := anonymous.(CriticalDirective); d.Name != "" {
		t.Errorf("anonymous critical should have empty name, got %q", d.Name)
	}

	named, err := parseDirectiveText("critical(mylock)", 0, 1)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if d := named.(CriticalDirective); d.Name != "mylock" {
		t.Errorf("incorrect name: %q", d.Name)
	}
}

func TestParseDirectiveText_CriticalMalformed(t *testing.T) {
	for _, bad := range []string{
		"critical noparens",
		"critical()",
		"critical(   )",
		"critical((foo))",
		"critical(a) garbage",
		"critical(123)",
	} {
		if _, err := parseDirectiveText(bad, 0, 1); err == nil {
			t.Errorf("expected error for %q", bad)
		}
	}
}

func TestParseDirectiveText_AtomicModes(t *testing.T) {
	for _, mode := range []string{"", "read", "write", "update"} {
		text := strings.TrimSpace("atomic " + mode)
		dir, err := parseDirectiveText(text, 0, 1)
		if err != nil {
			t.Fatalf("%q: unexpected error: %v", text, err)
		}
		if d := dir.(AtomicDirective); d.Mode != mode {
			t.Errorf("%q: mode %q want %q", text, d.Mode, mode)
		}
	}
	for _, bad := range []string{"atomic invalidmode", "atomic read write"} {
		if _, err := parseDirectiveText(bad, 0, 1); err == nil {
			t.Errorf("expected error for %q", bad)
		}
	}
}

func TestParseDirectiveText_Task(t *testing.T) {
	dir, err := parseDirectiveText("task depend(out:buff) private(temp)", 0, 1)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	d, ok := dir.(TaskDirective)
	if !ok {
		t.Fatalf("expected TaskDirective, got %T", dir)
	}
	if len(d.Clauses) != 2 {
		t.Errorf("expected 2 clauses, got %d", len(d.Clauses))
	}
}

func TestParseDirectiveText_TaskIfClause(t *testing.T) {
	dir, err := parseDirectiveText("task if(n > 0)", 0, 1)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if d := dir.(TaskDirective); len(d.Clauses) != 1 {
		t.Errorf("expected 1 clause, got %d", len(d.Clauses))
	}
}

func TestParseDirectiveText_Taskloop(t *testing.T) {
	dir, err := parseDirectiveText("taskloop grainsize(10) nogroup", 0, 1)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	d, ok := dir.(TaskloopDirective)
	if !ok {
		t.Fatalf("expected TaskloopDirective, got %T", dir)
	}
	if len(d.Clauses) != 2 {
		t.Errorf("expected 2 clauses, got %d", len(d.Clauses))
	}
}

func TestParseDirectiveText_EmptyAndUnknown(t *testing.T) {
	for _, bad := range []string{"", "   ", "unknowndirective"} {
		if _, err := parseDirectiveText(bad, 0, 1); err == nil {
			t.Errorf("expected error for %q", bad)
		}
	}
}

func TestParseDirectiveText_ClausePlacement(t *testing.T) {
	rejected := []string{
		"barrier private(x)",
		"master shared(y)",
		"section private(x)",
		"taskwait private(x)",
		"taskgroup private(x)",
		"parallel depend(in:x)",
		"parallel for depend(in:x)",
		"parallel sections depend(in:x)",
		"task schedule(static)",
		"task reduction(+:sum)",
		"single shared(x)",
		"parallel for barrier",
	}
	for _, bad := range rejected {
		if _, err := parseDirectiveText(bad, 0, 1); err == nil {
			t.Errorf("expected error for %q", bad)
		}
	}

	accepted := []string{
		"for reduction(+:x) lastprivate(y)",
		"for shared(x)",
		"parallel sections shared(x)",
		"sections lastprivate(x) reduction(+:s)",
		"parallel num_threads(4) if(n > 0)",
		"parallel for schedule(guided, 8) private(x)",
		"taskloop private(x) lastprivate(y) shared(z) reduction(+:s) grainsize(2) nogroup",
		"task private(x) firstprivate(y) shared(z) depend(inout:w) if(ok)",
		"single nowait",
	}
	for _, good := range accepted {
		if _, err := parseDirectiveText(good, 0, 1); err != nil {
			t.Errorf("%q: unexpected error: %v", good, err)
		}
	}
}

// =============================================================================
// Full integration - Parse() with real Go source code
// =============================================================================

func TestParse_ParallelBlock(t *testing.T) {
	src := `package main

func main() {
	//gompher parallel shared(global) private(local)
	{
		local = 1
		global = global + local
	}
}`
	result, err := Parse("test.go", src)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(result.Nodes) != 1 {
		t.Fatalf("expected 1 node, got %d", len(result.Nodes))
	}
	if _, ok := result.Nodes[0].Directive.(ParallelDirective); !ok {
		t.Errorf("expected ParallelDirective, got %T", result.Nodes[0].Directive)
	}
}

func TestParse_ForAndParallelFor(t *testing.T) {
	src := `package main

func main() {
	//gompher parallel
	{
		//gompher for
		for i := 0; i < 100; i++ {
		}

		//gompher parallel for schedule(static, 10)
		for i := 0; i < 100; i++ {
		}
	}
}`
	result, err := Parse("test.go", src)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(result.Nodes) != 3 {
		t.Fatalf("expected 3 nodes, got %d", len(result.Nodes))
	}
	forD, ok := result.Nodes[1].Directive.(ForDirective)
	if !ok {
		t.Fatalf("node 1: expected ForDirective, got %T", result.Nodes[1].Directive)
	}
	if forD.ForStmt() == nil {
		t.Errorf("expected a *ast.ForStmt target")
	}
	pf, ok := result.Nodes[2].Directive.(ParallelForDirective)
	if !ok {
		t.Fatalf("node 2: expected ParallelForDirective, got %T", result.Nodes[2].Directive)
	}
	if pf.Target == nil {
		t.Errorf("expected a target")
	}
}

func TestParse_RangeTargets(t *testing.T) {
	src := `package main

func main() {
	//gompher parallel for
	for i, v := range items {
		_ = i
		_ = v
	}

	//gompher taskloop
	for _, v := range items {
		_ = v
	}
}`
	result, err := Parse("test.go", src)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(result.Nodes) != 2 {
		t.Fatalf("expected 2 nodes, got %d", len(result.Nodes))
	}
	pf, ok := result.Nodes[0].Directive.(ParallelForDirective)
	if !ok {
		t.Fatalf("expected ParallelForDirective, got %T", result.Nodes[0].Directive)
	}
	if pf.RangeStmt() == nil {
		t.Errorf("expected a *ast.RangeStmt target, got %T", pf.Target)
	}
	tl, ok := result.Nodes[1].Directive.(TaskloopDirective)
	if !ok {
		t.Fatalf("expected TaskloopDirective, got %T", result.Nodes[1].Directive)
	}
	if tl.RangeStmt() == nil {
		t.Errorf("expected a *ast.RangeStmt target, got %T", tl.Target)
	}
}

func TestParse_Sections(t *testing.T) {
	src := `package main

func main() {
	//gompher parallel
	{
		//gompher sections
		{
			//gompher section
			{
				decodificarVideo()
			}

			//gompher section
			{
				decodificarAudio()
			}
		}
	}
}`
	result, err := Parse("test.go", src)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(result.Nodes) != 4 {
		t.Fatalf("expected 4 nodes, got %d", len(result.Nodes))
	}
}

func TestParse_ParallelSections(t *testing.T) {
	src := `package main

func main() {
	//gompher parallel sections
	{
		//gompher section
		{
			decodificarVideo()
		}

		//gompher section
		{
			decodificarAudio()
		}
	}
}`
	result, err := Parse("test.go", src)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(result.Nodes) != 3 {
		t.Fatalf("expected 3 nodes, got %d", len(result.Nodes))
	}
}

func TestParse_SingleMasterCritical(t *testing.T) {
	src := `package main

func main() {
	//gompher parallel
	{
		//gompher single nowait
		{
			log.Println("once")
		}

		//gompher master
		{
			fmt.Println("master only")
		}

		//gompher critical(mylock)
		{
			contador++
		}
	}
}`
	result, err := Parse("test.go", src)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(result.Nodes) != 4 {
		t.Fatalf("expected 4 nodes, got %d", len(result.Nodes))
	}
	if _, ok := result.Nodes[1].Directive.(SingleDirective); !ok {
		t.Errorf("node 1: expected SingleDirective")
	}
	if _, ok := result.Nodes[2].Directive.(MasterDirective); !ok {
		t.Errorf("node 2: expected MasterDirective")
	}
	crit, ok := result.Nodes[3].Directive.(CriticalDirective)
	if !ok {
		t.Fatalf("node 3: expected CriticalDirective")
	}
	if crit.Name != "mylock" {
		t.Errorf("name: got %q", crit.Name)
	}
}

func TestParse_Atomic(t *testing.T) {
	src := `package main

var contador int

func main() {
	//gompher parallel
	{
		//gompher atomic update
		contador++

		//gompher atomic
		contador = contador + 1
	}
}`
	result, err := Parse("test.go", src)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(result.Nodes) != 3 {
		t.Fatalf("expected 3 nodes, got %d", len(result.Nodes))
	}
	if _, ok := result.Nodes[1].Directive.(AtomicDirective); !ok {
		t.Errorf("node 1: expected AtomicDirective")
	}
	d := result.Nodes[2].Directive.(AtomicDirective)
	if _, ok := d.Node.(*ast.AssignStmt); !ok {
		t.Errorf("expected *ast.AssignStmt, got %T", d.Node)
	}
}

func TestParse_AtomicRejectsExprStmt(t *testing.T) {
	src := `package main

func main() {
	//gompher atomic
	sideEffect()
}`
	if _, err := Parse("test.go", src); err == nil {
		t.Fatal("expected error: atomic requires an assignment or ++/-- statement")
	}
}

func TestParse_Tasks(t *testing.T) {
	src := `package main

func main() {
	//gompher task depend(in:x)
	{
		procesar(x)
	}

	//gompher taskwait
}`
	result, err := Parse("test.go", src)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(result.Nodes) != 2 {
		t.Fatalf("expected 2 nodes, got %d", len(result.Nodes))
	}
	if _, ok := result.Nodes[0].Directive.(TaskDirective); !ok {
		t.Errorf("node 0: expected TaskDirective")
	}
	tw, ok := result.Nodes[1].Directive.(TaskwaitDirective)
	if !ok {
		t.Fatalf("node 1: expected TaskwaitDirective")
	}
	if _, ok := tw.Container.(*ast.BlockStmt); !ok {
		t.Errorf("expected taskwait container *ast.BlockStmt, got %T", tw.Container)
	}
}

func TestParse_BarrierContainers(t *testing.T) {
	src := `package main

func main() {
	for i := 0; i < 4; i++ {
		//gompher barrier
	}

	switch x {
	case 1:
		//gompher barrier
		_ = x
	}
}`
	result, err := Parse("test.go", src)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(result.Nodes) != 2 {
		t.Fatalf("expected 2 nodes, got %d", len(result.Nodes))
	}
	if _, ok := result.Nodes[0].Directive.(BarrierDirective).Container.(*ast.BlockStmt); !ok {
		t.Errorf("first barrier: expected *ast.BlockStmt container, got %T", result.Nodes[0].Directive.(BarrierDirective).Container)
	}
	if _, ok := result.Nodes[1].Directive.(BarrierDirective).Container.(*ast.CaseClause); !ok {
		t.Errorf("second barrier: expected *ast.CaseClause container, got %T", result.Nodes[1].Directive.(BarrierDirective).Container)
	}
}

func TestParse_BarrierInFuncLit(t *testing.T) {
	src := `package main

func main() {
	f := func() {
		//gompher barrier
	}
	_ = f
}`
	if _, err := Parse("test.go", src); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestParse_PointDirectiveInSwitchAndSelect(t *testing.T) {
	src := `package main

func main() {
	switch x := v.(type) {
	case int:
		//gompher taskwait
		_ = x
	}

	select {
	case <-ch:
		//gompher barrier
	}
}`
	result, err := Parse("test.go", src)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(result.Nodes) != 2 {
		t.Fatalf("expected 2 nodes, got %d", len(result.Nodes))
	}
	if _, ok := result.Nodes[0].Directive.(TaskwaitDirective).Container.(*ast.CaseClause); !ok {
		t.Errorf("taskwait: expected *ast.CaseClause container, got %T", result.Nodes[0].Directive.(TaskwaitDirective).Container)
	}
	if _, ok := result.Nodes[1].Directive.(BarrierDirective).Container.(*ast.CommClause); !ok {
		t.Errorf("barrier: expected *ast.CommClause container, got %T", result.Nodes[1].Directive.(BarrierDirective).Container)
	}
}

func TestParse_PointDirectiveInsideStructLiteralInFunc(t *testing.T) {
	src := `package main

func main() {
	x := struct {
		//gompher barrier
		A int
	}{}
	_ = x
}`
	if _, err := Parse("test.go", src); err == nil {
		t.Fatal("expected error: barrier inside a struct literal is not a statement")
	}
}

func TestParse_TaskgroupAndTaskloop(t *testing.T) {
	src := `package main

func main() {
	//gompher taskgroup
	{
		crearArbolRecursivo()
	}

	//gompher taskloop grainsize(5) nogroup
	for i := 0; i < 100; i++ {
	}
}`
	result, err := Parse("test.go", src)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(result.Nodes) != 2 {
		t.Fatalf("expected 2 nodes, got %d", len(result.Nodes))
	}
	d, ok := result.Nodes[1].Directive.(TaskloopDirective)
	if !ok {
		t.Fatalf("expected TaskloopDirective")
	}
	if d.ForStmt() == nil {
		t.Errorf("expected *ast.ForStmt target")
	}
}

func TestParse_MultipleDirectives(t *testing.T) {
	src := `package main

func main() {
	//gompher parallel for private(x)
	for i := 0; i < 100; i++ {
	}

	//gompher barrier

	//gompher parallel for reduction(+:suma)
	for i := 0; i < 10; i++ {
	}
}`
	result, err := Parse("test.go", src)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(result.Nodes) != 3 {
		t.Fatalf("expected 3 nodes, got %d", len(result.Nodes))
	}
}

func TestParse_NonGompherCommentIgnored(t *testing.T) {
	src := `package main

func main() {
	// this is a regular comment
	//gompher parallel
	{
		doWork()
	}
}`
	result, err := Parse("test.go", src)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(result.Nodes) != 1 {
		t.Fatalf("expected 1 node, got %d", len(result.Nodes))
	}
}

func TestParse_PlainCommentBetweenDirectiveAndTarget(t *testing.T) {
	src := `package main

func main() {
	//gompher parallel
	// the parallel team runs this block
	{
		doWork()
	}
}`
	if _, err := Parse("test.go", src); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestParse_BlockCommentBetweenDirectiveAndTarget(t *testing.T) {
	src := `package main

func main() {
	//gompher parallel
	/* the parallel team runs this block */
	{
		doWork()
	}
}`
	if _, err := Parse("test.go", src); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestParse_BlankLineThenCommentDetaches(t *testing.T) {
	src := `package main

func main() {
	//gompher parallel

	// note
	{
		doWork()
	}
}`
	if _, err := Parse("test.go", src); err == nil {
		t.Fatal("expected error: a blank line detaches the directive from its target")
	}
}

func TestParse_GompherPrefixWithoutSpaceIsNotDirective(t *testing.T) {
	src := `package main

func main() {
	//gompherlike is a normal comment
	x := 1
	_ = x
}`
	result, err := Parse("test.go", src)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(result.Nodes) != 0 {
		t.Fatalf("expected 0 nodes, got %d", len(result.Nodes))
	}
}

func TestParse_InvalidGoSyntax(t *testing.T) {
	src := `package main

func main() {
	this is not valid go
}`
	if _, err := Parse("test.go", src); err == nil {
		t.Fatal("expected error for invalid Go syntax")
	}
}

func TestParse_InvalidGompherDirective(t *testing.T) {
	src := `package main

func main() {
	//gompher unknowndirective
	{}
}`
	if _, err := Parse("test.go", src); err == nil {
		t.Fatal("expected error for invalid gompher directive")
	}
}

func TestParse_ClauseErrorHasFileLine(t *testing.T) {
	src := `package main

func main() {
	//gompher parallel private()
	{
	}
}`
	_, err := Parse("demo.go", src)
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), "demo.go:4") {
		t.Errorf("expected file:line in error, got: %v", err)
	}
}

// =============================================================================
// Semantic validations
// =============================================================================

func TestParse_ForOnNonLoop(t *testing.T) {
	for _, directive := range []string{"for", "parallel for", "taskloop"} {
		src := `package main

func main() {
	//gompher ` + directive + `
	{
		x := 1
		_ = x
	}
}`
		if _, err := Parse("test.go", src); err == nil {
			t.Errorf("expected error: //gompher %s must target a loop", directive)
		}
	}
}

func TestParse_BlockDirectiveOnNonBlock(t *testing.T) {
	src := `package main

func main() {
	//gompher parallel
	for i := 0; i < 10; i++ {
	}
}`
	if _, err := Parse("test.go", src); err == nil {
		t.Fatal("expected error: parallel must target a block")
	}
}

func TestParse_AtomicOnBlock(t *testing.T) {
	src := `package main

func main() {
	//gompher atomic
	{
		x := 1
		_ = x
	}
}`
	if _, err := Parse("test.go", src); err == nil {
		t.Fatal("expected error: atomic must target an assignment or ++/--")
	}
}

func TestParse_BlankLineBetweenDirectiveAndBlock(t *testing.T) {
	src := `package main

func main() {
	//gompher parallel

	{
		x := 1
		_ = x
	}
}`
	if _, err := Parse("test.go", src); err == nil {
		t.Fatal("expected error: blank line between directive and block")
	}
}

func TestParse_DirectiveWithoutTarget(t *testing.T) {
	src := `package main

func main() {
	doWork()
	//gompher parallel
}`
	if _, err := Parse("test.go", src); err == nil {
		t.Fatal("expected error: directive without target")
	}
}

func TestParse_PointDirectiveAtPackageScope(t *testing.T) {
	for _, directive := range []string{"barrier", "taskwait"} {
		src := `package main

//gompher ` + directive + `

var x int
`
		if _, err := Parse("test.go", src); err == nil {
			t.Errorf("expected error: %s at package scope", directive)
		}
	}
}

func TestParse_PointDirectiveInsideStruct(t *testing.T) {
	for _, directive := range []string{"barrier", "taskwait"} {
		src := `package main

type S struct {
	//gompher ` + directive + `
	X int
}
`
		if _, err := Parse("test.go", src); err == nil {
			t.Errorf("expected error: %s inside struct", directive)
		}
	}
}

func TestParse_SectionOutsideSections(t *testing.T) {
	src := `package main

func main() {
	//gompher section
	{
		doWork()
	}
}`
	if _, err := Parse("test.go", src); err == nil {
		t.Fatal("expected error: section must appear inside sections")
	}
}

func TestParse_SectionNestedInsideIfInSections(t *testing.T) {
	src := `package main

func main() {
	//gompher sections
	{
		//gompher section
		{
			if ok {
				//gompher section
				{
					doWork()
				}
			}
		}
	}
}`
	if _, err := Parse("test.go", src); err == nil {
		t.Fatal("expected error: nested section is not a direct child of sections")
	}
}

func TestParse_NonSectionStatementInsideSections(t *testing.T) {
	src := `package main

func main() {
	//gompher sections
	{
		//gompher section
		{
			doWork()
		}

		strayCall()
	}
}`
	if _, err := Parse("test.go", src); err == nil {
		t.Fatal("expected error: non-section statement directly inside sections")
	}
}

func TestParse_SectionMissingDirectiveInsideSections(t *testing.T) {
	src := `package main

func main() {
	//gompher sections
	{
		{
			doWork()
		}
	}
}`
	if _, err := Parse("test.go", src); err == nil {
		t.Fatal("expected error: block inside sections lacks //gompher section")
	}
}

// =============================================================================
// Multiple directives on one statement
// =============================================================================

func TestParse_MultipleDirectivesOneStatement(t *testing.T) {
	src := `package main

func main() {
	//gompher parallel
	//gompher for
	{
		doWork()
	}
}`
	if _, err := Parse("test.go", src); err == nil {
		t.Fatal("expected error: two directives annotate one statement")
	}
}

// =============================================================================
// ParseFile with a shared FileSet
// =============================================================================

func TestParseFile_SharesFileSet(t *testing.T) {
	fset := newFileSet(t)
	src := "package main\n\nfunc main() {\n\t//gompher barrier\n}\n"
	result, err := ParseFile(fset, "a.go", src)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.FileSet != fset {
		t.Error("ParseFile should reuse the caller's FileSet")
	}
	if pos := fset.Position(result.File.Pos()); pos.Filename != "a.go" {
		t.Errorf("expected filename a.go in FileSet, got %q", pos.Filename)
	}
}

// =============================================================================
// Interface contracts - verify every concrete type implements its interface
// =============================================================================

func TestDirectiveKind_AllTypes(t *testing.T) {
	cases := []struct {
		dir      Directive
		expected DirectiveKind
	}{
		{ParallelDirective{}, DirParallel},
		{ForDirective{}, DirFor},
		{ParallelForDirective{}, DirParallelFor},
		{SectionsDirective{}, DirSections},
		{ParallelSectionsDirective{}, DirParallelSections},
		{SectionDirective{}, DirSection},
		{SingleDirective{}, DirSingle},
		{MasterDirective{}, DirMaster},
		{CriticalDirective{}, DirCritical},
		{BarrierDirective{}, DirBarrier},
		{AtomicDirective{}, DirAtomic},
		{TaskDirective{}, DirTask},
		{TaskwaitDirective{}, DirTaskwait},
		{TaskgroupDirective{}, DirTaskgroup},
		{TaskloopDirective{}, DirTaskloop},
	}
	for _, tc := range cases {
		if got := tc.dir.directiveKind(); got != tc.expected {
			t.Errorf("%T: expected kind %q, got %q", tc.dir, tc.expected, got)
		}
	}
}

func TestDirectiveLine_AllTypes(t *testing.T) {
	cases := []struct {
		dir      Directive
		expected int
	}{
		{ParallelDirective{pos: pos{Line: 1}}, 1},
		{ForDirective{pos: pos{Line: 2}}, 2},
		{ParallelForDirective{pos: pos{Line: 3}}, 3},
		{SectionsDirective{pos: pos{Line: 4}}, 4},
		{ParallelSectionsDirective{pos: pos{Line: 15}}, 15},
		{SectionDirective{pos: pos{Line: 5}}, 5},
		{SingleDirective{pos: pos{Line: 6}}, 6},
		{MasterDirective{pos: pos{Line: 7}}, 7},
		{CriticalDirective{pos: pos{Line: 8}}, 8},
		{BarrierDirective{pos: pos{Line: 9}}, 9},
		{AtomicDirective{pos: pos{Line: 10}}, 10},
		{TaskDirective{pos: pos{Line: 11}}, 11},
		{TaskwaitDirective{pos: pos{Line: 12}}, 12},
		{TaskgroupDirective{pos: pos{Line: 13}}, 13},
		{TaskloopDirective{pos: pos{Line: 14}}, 14},
	}
	for _, tc := range cases {
		if got := tc.dir.line(); got != tc.expected {
			t.Errorf("%T: expected line %d, got %d", tc.dir, tc.expected, got)
		}
	}
}

func TestClauseKind_AllTypes(t *testing.T) {
	cases := []struct {
		clause   Clause
		expected ClauseKind
	}{
		{PrivateClause{}, ClausePrivate},
		{FirstPrivateClause{}, ClauseFirstPrivate},
		{LastPrivateClause{}, ClauseLastPrivate},
		{SharedClause{}, ClauseShared},
		{ReductionClause{}, ClauseReduction},
		{ScheduleClause{}, ClauseSchedule},
		{DependClause{}, ClauseDepend},
		{GrainsizeClause{}, ClauseGrainsize},
		{NumThreadsClause{}, ClauseNumThreads},
		{IfClause{}, ClauseIf},
		{NowaitClause{}, ClauseNowait},
		{NogroupClause{}, ClauseNogroup},
	}
	for _, tc := range cases {
		if got := tc.clause.clauseKind(); got != tc.expected {
			t.Errorf("%T: expected kind %q, got %q", tc.clause, tc.expected, got)
		}
	}
}

// =============================================================================
// Internal helpers - direct calls to unexported functions
// =============================================================================

func TestValidateClauses_KindNotInMap(t *testing.T) {
	if err := validateClauses(DirBarrier, []Clause{PrivateClause{Vars: []string{"x"}}}); err == nil {
		t.Fatal("expected error: barrier not in validClauses map")
	}
	if err := validateClauses(DirBarrier, nil); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestMakeVarListClause_UnknownKind(t *testing.T) {
	if _, err := makeVarListClause("impossible", nil); err == nil {
		t.Fatal("expected error for unknown clause kind")
	}
}

func TestBuildDirective_UnknownKind(t *testing.T) {
	if _, err := buildDirective(DirectiveKind("bogusss"), "", pos{}); err == nil {
		t.Fatal("expected error for unknown kind")
	}
}
