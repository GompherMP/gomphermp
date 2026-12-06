package analyzer

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"

	"github.com/gomphermp/gomphermp/internal/parser"
)

// concurrentRegion reports whether a directive kind executes its body on more
// than one goroutine at a time (or repeats it once per parallel iteration).
func concurrentRegion(kind parser.DirectiveKind) bool {
	switch kind {
	case parser.DirParallel, parser.DirFor, parser.DirParallelFor,
		parser.DirSections, parser.DirParallelSections,
		parser.DirTask, parser.DirTaskloop:
		return true
	}
	return false
}

// repeatingRegion reports whether the directive body/iterations repeat under
// concurrency, so that any write it performs happens many times.
func repeatingRegion(kind parser.DirectiveKind) bool {
	switch kind {
	case parser.DirParallel, parser.DirFor, parser.DirParallelFor, parser.DirTaskloop:
		return true
	}
	return false
}

// synchronizedKind reports whether a construct serializes the statements in
// its body with respect to the rest of the team.
func synchronizedKind(kind parser.DirectiveKind) bool {
	switch kind {
	case parser.DirCritical, parser.DirAtomic, parser.DirSingle, parser.DirMaster:
		return true
	}
	return false
}

// loopKind reports whether the directive distributes a loop's iterations.
func loopKind(kind parser.DirectiveKind) bool {
	switch kind {
	case parser.DirFor, parser.DirParallelFor, parser.DirTaskloop:
		return true
	}
	return false
}

// frame is one directive that lexically contains the statement under analysis.
type frame struct {
	dir    parser.Directive
	kind   parser.DirectiveKind
	target ast.Node
}

// pendingUnit classifies the sibling scope a deferred write belongs to.
type pendingUnit int

const (
	unitSection pendingUnit = iota
	unitTask
)

// pendingWrite is a write deferred until all sibling writes are known: a write
// to one section is only a race if another section writes the same variable,
// and a task's indexed write is only a race if another task (or a repeated
// instance of the same task) writes the same location.
type pendingWrite struct {
	diag        Diagnostic
	unitType    pendingUnit
	group       ast.Node // sections region or task synchronization scope
	unit        ast.Node // section block or task body
	variable    string   // root variable name
	locationKey string   // full written expression (tasks only)
	repeated    bool     // task instantiated more than once
}

// fileAnalysis holds the per-file state of one analysis pass.
type fileAnalysis struct {
	result     *parser.ParseResult
	checked    *checkedPackage
	fset       *token.FileSet
	parents    map[ast.Node]ast.Node
	targetDirs map[ast.Node]parser.Directive

	diags   []Diagnostic
	pending []pendingWrite

	sharedSeen map[string]bool
}

func newFileAnalysis(result *parser.ParseResult, checked *checkedPackage) *fileAnalysis {
	if result == nil || result.File == nil || checked == nil {
		return nil
	}
	fa := &fileAnalysis{
		result:     result,
		checked:    checked,
		fset:       result.FileSet,
		parents:    buildParentMap(result.File),
		targetDirs: make(map[ast.Node]parser.Directive),
		sharedSeen: make(map[string]bool),
	}
	for _, annotated := range result.Nodes {
		if target := directiveTarget(annotated.Directive); target != nil {
			fa.targetDirs[target] = annotated.Directive
		}
	}
	return fa
}

// analyze walks every write in the file and emits the diagnostics it finds.
func (fa *fileAnalysis) analyze() []Diagnostic {
	ast.Inspect(fa.result.File, func(n ast.Node) bool {
		switch stmt := n.(type) {
		case *ast.AssignStmt:
			fa.analyzeAssign(stmt)
		case *ast.IncDecStmt:
			fa.analyzeIncDec(stmt)
		}
		return true
	})

	fa.analyzeTasks()
	fa.finishPending()
	return fa.diags
}

// frameChain returns the directives enclosing n, innermost first. It stops at
// the enclosing function boundary: a write inside a function literal belongs
// to that literal's own (sequential) execution, not to the region that merely
// defines it.
func (fa *fileAnalysis) frameChain(n ast.Node) []frame {
	var chain []frame
	node := fa.parents[n]
	for node != nil {
		switch node.(type) {
		case *ast.FuncLit, *ast.FuncDecl:
			return chain
		}
		if d, ok := fa.targetDirs[node]; ok {
			chain = append(chain, frame{dir: d, kind: directiveKindOf(d), target: node})
		}
		node = fa.parents[node]
	}
	return chain
}

// analyzeAssign inspects one assignment's left-hand sides.
func (fa *fileAnalysis) analyzeAssign(stmt *ast.AssignStmt) {
	// An assignment that is itself the target of an atomic directive is
	// synchronized by construction.
	if d, ok := fa.targetDirs[stmt]; ok && directiveKindOf(d) == parser.DirAtomic {
		return
	}
	if fa.isLoopHeaderWrite(stmt) {
		return
	}

	compound := stmt.Tok != token.ASSIGN && stmt.Tok != token.DEFINE
	for _, lhs := range stmt.Lhs {
		if id, ok := lhs.(*ast.Ident); ok {
			if id.Name == "_" {
				continue
			}
			// A variable newly declared by := is local to the goroutine that
			// declares it, not a write to an outer shared variable.
			if stmt.Tok == token.DEFINE {
				if obj := fa.checked.info.Defs[id]; obj != nil && obj.Pos() == id.Pos() {
					continue
				}
			}
		}
		fa.analyzeWriteTarget(stmt, lhs, compound)
	}
}

// analyzeIncDec inspects one x++ / x-- statement.
func (fa *fileAnalysis) analyzeIncDec(stmt *ast.IncDecStmt) {
	if d, ok := fa.targetDirs[stmt]; ok && directiveKindOf(d) == parser.DirAtomic {
		return
	}
	if fa.isLoopHeaderWrite(stmt) {
		return
	}
	fa.analyzeWriteTarget(stmt, stmt.X, true)
}

// isLoopHeaderWrite reports whether stmt is the init or post statement of a
// loop that a directive parallelizes. Those touch only the loop's own counter.
func (fa *fileAnalysis) isLoopHeaderWrite(stmt ast.Stmt) bool {
	for _, f := range fa.frameChain(stmt) {
		if !loopKind(f.kind) {
			continue
		}
		loop, _ := f.target.(*ast.ForStmt)
		if loop == nil {
			continue
		}
		if ast.Stmt(loop.Init) == stmt || loop.Post == stmt {
			return true
		}
	}
	return false
}

// analyzeWriteTarget classifies one written expression.
func (fa *fileAnalysis) analyzeWriteTarget(stmt ast.Stmt, lhs ast.Expr, compound bool) {
	chain := fa.frameChain(stmt)

	// Walk the chain innermost-first. The first of a synchronization construct
	// or a concurrent region decides: a write inside a critical (even nested in
	// a parallel region) is serialized, but a write inside a task that merely
	// sits inside a critical is not.
	concurrent := false
	synchronized := false
	for _, f := range chain {
		if synchronizedKind(f.kind) {
			synchronized = true
			break
		}
		if concurrentRegion(f.kind) {
			concurrent = true
			break
		}
	}
	if !concurrent || synchronized {
		return
	}

	rootExpr := rootExprOf(lhs)
	root := fa.varOf(rootExpr)
	if root == nil {
		return
	}

	if fa.suppressedByClause(root, chain) {
		return
	}
	if fa.suppressedByDepend(root, chain) {
		return
	}
	// A variable declared inside an enclosing concurrent region lives on a
	// single goroutine's stack, so writes to it are goroutine-local.
	if fa.declaredInsideRegion(root, chain) {
		return
	}

	diag := fa.writeDiagnostic(stmt, root, compound)
	innermost := innermostConcurrent(chain)

	if isIndexExpr(lhs) {
		if fa.safeIndex(lhs, chain) {
			return
		}
	}

	switch {
	case innermost == nil:
		return
	case innermost.kind == parser.DirSections || innermost.kind == parser.DirParallelSections:
		fa.pending = append(fa.pending, pendingWrite{
			diag:        diag,
			unitType:    unitSection,
			group:       innermost.target,
			unit:        nearestKind(chain, parser.DirSection),
			variable:    root.Name(),
			locationKey: types.ExprString(lhs),
		})
	case innermost.kind == parser.DirTask && isIndexExpr(lhs):
		fa.pending = append(fa.pending, pendingWrite{
			diag:        diag,
			unitType:    unitTask,
			group:       fa.taskGroupKey(chain),
			unit:        innermost.target,
			variable:    root.Name(),
			locationKey: root.Name() + "\x00" + types.ExprString(lhs),
			repeated:    fa.taskRepeated(innermost.target),
		})
	default:
		fa.emit(diag, chain, root)
	}
}

// emit records a GOMPHER101 diagnostic and, when the root variable is also
// listed as shared on an enclosing region, a redundant-clause warning.
func (fa *fileAnalysis) emit(d Diagnostic, chain []frame, root *types.Var) {
	fa.diags = append(fa.diags, d)

	for _, f := range chain {
		if !concurrentRegion(f.kind) || !hasSharedClause(f.dir, root.Name()) {
			continue
		}
		key := fmt.Sprintf("%d|%s", directivePos(f.dir), root.Name())
		if fa.sharedSeen[key] {
			continue
		}
		fa.sharedSeen[key] = true
		fa.diags = append(fa.diags, Diagnostic{
			Pos:      fa.fset.Position(directivePos(f.dir)),
			Severity: SeverityWarning,
			Code:     CodeSuspicious,
			Message:  fmt.Sprintf("variable %q is declared shared but written without synchronization", root.Name()),
			Hint:     "remove the shared clause, or protect the write with //gompher critical, //gompher atomic, or a reduction",
		})
	}
}

// writeDiagnostic builds the GOMPHER101 diagnostic for one write.
func (fa *fileAnalysis) writeDiagnostic(stmt ast.Stmt, root *types.Var, compound bool) Diagnostic {
	var hint string
	if compound {
		hint = fmt.Sprintf("consider reduction(+:%s), //gompher atomic, or //gompher critical", root.Name())
	} else {
		hint = fmt.Sprintf("consider private(%s), lastprivate(%s), or protecting with //gompher critical", root.Name(), root.Name())
	}
	return Diagnostic{
		Pos:      fa.fset.Position(stmt.Pos()),
		Severity: SeverityWarning,
		Code:     CodeSharedWrite,
		Message:  fmt.Sprintf("unsynchronized write to shared variable %q from a concurrent region", root.Name()),
		Hint:     hint,
	}
}

// suppressedByClause reports whether the variable appears in a data-sharing
// clause (private, firstprivate, lastprivate, reduction) on any enclosing
// concurrent region.
func (fa *fileAnalysis) suppressedByClause(root *types.Var, chain []frame) bool {
	name := root.Name()
	for _, f := range chain {
		if !concurrentRegion(f.kind) {
			continue
		}
		if clauseDeclaresPrivate(f.dir, name) {
			return true
		}
	}
	return false
}

// suppressedByDepend reports whether a task's depend(out|inout) clause covers
// the written variable.
//
// Depend expressions are parsed independently by the directive parser, so their
// identifiers are not part of the type checker's Uses map. Resolution therefore
// compares root identifier names, and falls back to object identity when the
// checker happens to know the identifier.
func (fa *fileAnalysis) suppressedByDepend(root *types.Var, chain []frame) bool {
	for _, f := range chain {
		if f.kind != parser.DirTask {
			continue
		}
		for _, clause := range directiveClauses(f.dir) {
			dep, ok := clause.(parser.DependClause)
			if !ok || (dep.Type != "out" && dep.Type != "inout") {
				continue
			}
			for _, expr := range dep.Exprs {
				base := rootExprOf(expr)
				if id, ok := base.(*ast.Ident); ok && id.Name == root.Name() {
					return true
				}
				if item := fa.varOf(base); item != nil && item == root {
					return true
				}
			}
		}
	}
	return false
}

// declaredInsideRegion reports whether v is declared inside the span of any
// enclosing concurrent region.
func (fa *fileAnalysis) declaredInsideRegion(v *types.Var, chain []frame) bool {
	pos := v.Pos()
	if !pos.IsValid() {
		return false
	}
	for _, f := range chain {
		if !concurrentRegion(f.kind) || f.target == nil {
			continue
		}
		if fa.insideRange(pos, f.target) {
			return true
		}
	}
	return false
}

// insideRange reports whether pos falls inside node's source span. Positions are
// only comparable when both live in the same token.File, so a caller that built
// separate FileSets per file degrades to "not inside" instead of comparing
// unrelated offsets.
func (fa *fileAnalysis) insideRange(pos token.Pos, node ast.Node) bool {
	if fa.fset == nil || !pos.IsValid() || node == nil || !node.Pos().IsValid() {
		return false
	}
	file := fa.fset.File(node.Pos())
	if file == nil || file != fa.fset.File(pos) {
		return false
	}
	return pos >= node.Pos() && pos <= node.End()
}

// safeIndex reports whether an indexed write is partitioned by its index: at
// least one index expression mentions a per-iteration value (a loop induction
// variable, a variable local to the region, or a private/firstprivate task
// variable).
func (fa *fileAnalysis) safeIndex(lhs ast.Expr, chain []frame) bool {
	indices := indexExpressions(lhs)
	if len(indices) == 0 {
		return false
	}

	var innermost ast.Node
	if f := innermostConcurrent(chain); f != nil {
		innermost = f.target
	}

	perWorker := make(map[*types.Var]bool)
	for _, f := range chain {
		if f.kind != parser.DirTask {
			continue
		}
		for _, clause := range directiveClauses(f.dir) {
			switch c := clause.(type) {
			case parser.PrivateClause:
				for _, name := range c.Vars {
					if v := fa.namedVar(name, f); v != nil {
						perWorker[v] = true
					}
				}
			case parser.FirstPrivateClause:
				for _, name := range c.Vars {
					if v := fa.namedVar(name, f); v != nil {
						perWorker[v] = true
					}
				}
			}
		}
	}

	for _, index := range indices {
		if fa.indexMentionsPerWorker(index, chain, innermost, perWorker) {
			return true
		}
	}
	return false
}

// indexMentionsPerWorker reports whether index references a value that differs
// across the concurrent executions writing through it.
func (fa *fileAnalysis) indexMentionsPerWorker(index ast.Expr, chain []frame, innermost ast.Node, perWorker map[*types.Var]bool) bool {
	found := false
	ast.Inspect(index, func(n ast.Node) bool {
		if found {
			return false
		}
		id, ok := n.(*ast.Ident)
		if !ok {
			return true
		}
		v := fa.varOf(id)
		if v == nil {
			return true
		}
		if perWorker[v] {
			found = true
			return false
		}
		if innermost != nil && fa.insideRange(v.Pos(), innermost) {
			found = true
			return false
		}
		for _, f := range chain {
			if loopKind(f.kind) && fa.loopVars(f.dir)[v] {
				found = true
				return false
			}
		}
		return true
	})
	return found
}

// namedVar resolves a clause variable name against the directive's target
// scope. It is best-effort: an unresolved name simply never suppresses.
func (fa *fileAnalysis) namedVar(name string, f frame) *types.Var {
	if f.target == nil {
		return nil
	}
	scope := fa.checked.info.Scopes[f.target]
	if scope == nil {
		return nil
	}
	_, obj := scope.LookupParent(name, f.target.Pos())
	if v, ok := obj.(*types.Var); ok && !v.IsField() {
		return v
	}
	return nil
}

// loopVars returns the induction variables of a loop directive.
func (fa *fileAnalysis) loopVars(d parser.Directive) map[*types.Var]bool {
	out := make(map[*types.Var]bool)
	var stmt ast.Stmt
	switch v := d.(type) {
	case parser.ForDirective:
		stmt = v.Target
	case parser.ParallelForDirective:
		stmt = v.Target
	case parser.TaskloopDirective:
		stmt = v.Target
	}
	switch s := stmt.(type) {
	case *ast.ForStmt:
		if init, ok := s.Init.(*ast.AssignStmt); ok {
			for _, lhs := range init.Lhs {
				if id, ok := lhs.(*ast.Ident); ok {
					if v := fa.varOf(id); v != nil {
						out[v] = true
					}
				}
			}
		}
	case *ast.RangeStmt:
		for _, expr := range []ast.Expr{s.Key, s.Value} {
			if id, ok := expr.(*ast.Ident); ok {
				if v := fa.varOf(id); v != nil {
					out[v] = true
				}
			}
		}
	}
	return out
}

func hasSharedClause(d parser.Directive, name string) bool {
	for _, clause := range directiveClauses(d) {
		if c, ok := clause.(parser.SharedClause); ok && contains(c.Vars, name) {
			return true
		}
	}
	return false
}

// clauseDeclaresPrivate reports whether a clause scopes name to one goroutine.
func clauseDeclaresPrivate(d parser.Directive, name string) bool {
	for _, clause := range directiveClauses(d) {
		switch c := clause.(type) {
		case parser.PrivateClause:
			if contains(c.Vars, name) {
				return true
			}
		case parser.FirstPrivateClause:
			if contains(c.Vars, name) {
				return true
			}
		case parser.LastPrivateClause:
			if contains(c.Vars, name) {
				return true
			}
		case parser.ReductionClause:
			if contains(c.Vars, name) {
				return true
			}
		}
	}
	return false
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// innermostConcurrent returns the innermost enclosing concurrency directive.
func innermostConcurrent(chain []frame) *frame {
	for i := range chain {
		if concurrentRegion(chain[i].kind) {
			return &chain[i]
		}
	}
	return nil
}

// nearestKind returns the target of the nearest enclosing frame of kind.
func nearestKind(chain []frame, kind parser.DirectiveKind) ast.Node {
	for _, f := range chain {
		if f.kind == kind {
			return f.target
		}
	}
	return nil
}

// taskGroupKey identifies the synchronization scope of a task: its enclosing
// taskgroup, else its enclosing task, else the enclosing function body.
func (fa *fileAnalysis) taskGroupKey(chain []frame) ast.Node {
	for _, f := range chain {
		if f.kind == parser.DirTaskgroup {
			return f.target
		}
	}
	for _, f := range chain {
		if f.kind == parser.DirTask {
			return f.target
		}
	}
	var node ast.Node = fa.result.File
	for _, f := range chain {
		node = f.target
	}
	for n := node; n != nil; n = fa.parents[n] {
		switch v := n.(type) {
		case *ast.FuncDecl:
			return v.Body
		case *ast.FuncLit:
			return v.Body
		}
	}
	return fa.result.File
}

// taskRepeated reports whether one syntactic task can be instantiated more than
// once: it sits inside a loop, or inside a repeating concurrent region.
func (fa *fileAnalysis) taskRepeated(task ast.Node) bool {
	for node := fa.parents[task]; node != nil; node = fa.parents[node] {
		if d, ok := fa.targetDirs[node]; ok {
			if repeatingRegion(directiveKindOf(d)) {
				return true
			}
		}
		switch node.(type) {
		case *ast.ForStmt, *ast.RangeStmt:
			return true
		case *ast.FuncDecl, *ast.FuncLit:
			return false
		}
	}
	return false
}

// sectionKey identifies which memory a section write targets. It uses the full
// written expression so `a[i]` in one section and `a[j]` in another only count
// as the same location when they are actually the same expression; a plain
// variable write always uses its name.
func sectionKey(p pendingWrite) string {
	if p.locationKey == "" {
		return p.variable
	}
	return p.variable + "\x00" + p.locationKey
}

// finishPending resolves the deferred section and task writes.
func (fa *fileAnalysis) finishPending() {
	type units map[string]map[ast.Node]bool
	sectionUnits := make(map[ast.Node]units)
	taskUnits := make(map[ast.Node]units)
	taskRepeated := make(map[ast.Node]map[string]bool)

	for _, p := range fa.pending {
		if p.group == nil || p.unit == nil {
			fa.diags = append(fa.diags, p.diag)
			continue
		}
		if p.unitType == unitSection {
			key := sectionKey(p)
			if sectionUnits[p.group] == nil {
				sectionUnits[p.group] = make(units)
			}
			if sectionUnits[p.group][key] == nil {
				sectionUnits[p.group][key] = make(map[ast.Node]bool)
			}
			sectionUnits[p.group][key][p.unit] = true
			continue
		}
		key := p.locationKey
		if taskUnits[p.group] == nil {
			taskUnits[p.group] = make(units)
			taskRepeated[p.group] = make(map[string]bool)
		}
		if taskUnits[p.group][key] == nil {
			taskUnits[p.group][key] = make(map[ast.Node]bool)
		}
		taskUnits[p.group][key][p.unit] = true
		if p.repeated {
			taskRepeated[p.group][key] = true
		}
	}

	for _, p := range fa.pending {
		if p.group == nil || p.unit == nil {
			continue
		}
		if p.unitType == unitSection {
			key := sectionKey(p)
			if len(sectionUnits[p.group][key]) >= 2 {
				fa.diags = append(fa.diags, p.diag)
			}
			continue
		}
		key := p.locationKey
		if len(taskUnits[p.group][key]) >= 2 || taskRepeated[p.group][key] {
			fa.diags = append(fa.diags, p.diag)
		}
	}
}

// analyzeTasks emits a GOMPHER102 warning for tasks that are not enclosed in
// any synchronization scope (taskgroup or parallel region).
func (fa *fileAnalysis) analyzeTasks() {
	for _, annotated := range fa.result.Nodes {
		d := annotated.Directive
		if directiveKindOf(d) != parser.DirTask {
			continue
		}
		target := directiveTarget(d)
		if target == nil {
			continue
		}
		if fa.taskEnclosed(target) {
			continue
		}
		fa.diags = append(fa.diags, Diagnostic{
			Pos:      fa.fset.Position(directivePos(d)),
			Severity: SeverityWarning,
			Code:     CodeSuspicious,
			Message:  "task is not enclosed in a taskgroup or parallel region and may outlive its spawning scope",
			Hint:     "wrap the task in //gompher taskgroup or //gompher parallel",
		})
	}
}

// taskEnclosed reports whether a task target sits inside a taskgroup, a task,
// a taskloop or a parallel region.
func (fa *fileAnalysis) taskEnclosed(target ast.Node) bool {
	for node := fa.parents[target]; node != nil; node = fa.parents[node] {
		enclosing, ok := fa.targetDirs[node]
		if !ok {
			continue
		}
		switch directiveKindOf(enclosing) {
		case parser.DirTaskgroup, parser.DirTask, parser.DirTaskloop,
			parser.DirParallel, parser.DirParallelFor, parser.DirParallelSections:
			return true
		}
	}
	return false
}

// buildParentMap records the direct parent of every node in file.
func buildParentMap(file *ast.File) map[ast.Node]ast.Node {
	parents := make(map[ast.Node]ast.Node)
	var stack []ast.Node
	ast.Inspect(file, func(n ast.Node) bool {
		if n == nil {
			stack = stack[:len(stack)-1]
			return true
		}
		if len(stack) > 0 {
			parents[n] = stack[len(stack)-1]
		}
		stack = append(stack, n)
		return true
	})
	return parents
}

// rootExprOf unwraps index, selector, pointer and paren chains down to the
// base expression whose variable owns the memory being written.
func rootExprOf(e ast.Expr) ast.Expr {
	for {
		switch v := e.(type) {
		case *ast.IndexExpr:
			e = v.X
		case *ast.IndexListExpr:
			e = v.X
		case *ast.ParenExpr:
			e = v.X
		case *ast.StarExpr:
			e = v.X
		case *ast.SelectorExpr:
			e = v.X
		default:
			return e
		}
	}
}

// isIndexExpr reports whether a written expression goes through an index.
func isIndexExpr(e ast.Expr) bool {
	for {
		switch v := e.(type) {
		case *ast.IndexExpr, *ast.IndexListExpr:
			return true
		case *ast.ParenExpr:
			e = v.X
		case *ast.StarExpr:
			e = v.X
		case *ast.SelectorExpr:
			e = v.X
		default:
			return false
		}
	}
}

// indexExpressions returns every index expression in an indexed write chain.
func indexExpressions(e ast.Expr) []ast.Expr {
	var out []ast.Expr
	for {
		switch v := e.(type) {
		case *ast.IndexExpr:
			out = append(out, v.Index)
			e = v.X
		case *ast.IndexListExpr:
			out = append(out, v.Indices...)
			e = v.X
		case *ast.ParenExpr:
			e = v.X
		case *ast.StarExpr:
			e = v.X
		case *ast.SelectorExpr:
			e = v.X
		default:
			return out
		}
	}
}

// varOf resolves an expression to the *types.Var it denotes, if any.
func (fa *fileAnalysis) varOf(e ast.Expr) *types.Var {
	id, ok := e.(*ast.Ident)
	if !ok || id.Name == "_" {
		return nil
	}
	if obj := fa.checked.info.Uses[id]; obj != nil {
		v, _ := obj.(*types.Var)
		return v
	}
	if obj := fa.checked.info.Defs[id]; obj != nil {
		v, _ := obj.(*types.Var)
		return v
	}
	return nil
}
