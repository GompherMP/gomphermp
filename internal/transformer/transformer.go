// Package transformer rewrites a parsed Go program that contains //gompher
// directives into an equivalent program that calls the gomphermp runtime.
package transformer

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"sort"

	"github.com/gomphermp/gomphermp/internal/parser"
)

// Transform validates and rewrites every //gompher directive in one parsed
// file. Variables and types declared in sibling files are not visible; use
// TransformPackage for a multi-file package.
func Transform(result *parser.ParseResult) (*parser.ParseResult, error) {
	if result == nil {
		return nil, nil
	}
	if result.File == nil {
		return result, nil
	}
	if err := Validate(result); err != nil {
		return nil, err
	}
	pkgInfo, err := typecheck([]*parser.ParseResult{result})
	if err != nil {
		return nil, err
	}
	if err := transformResult(result, pkgInfo); err != nil {
		return nil, err
	}
	return result, nil
}

// TransformPackage type-checks every file of one package together (so a
// directive in one file resolves variables and named types declared in
// sibling files), then validates and rewrites each file that contains
// directives.
func TransformPackage(results []*parser.ParseResult) error {
	if len(results) == 0 {
		return nil
	}
	valid := 0
	for _, result := range results {
		if result == nil || result.File == nil {
			continue
		}
		valid++
		if err := Validate(result); err != nil {
			return err
		}
	}
	if valid == 0 {
		return nil
	}

	pkgInfo, err := typecheck(results)
	if err != nil {
		return err
	}

	for _, result := range results {
		if result == nil || result.File == nil || len(result.Nodes) == 0 {
			continue
		}
		if err := transformResult(result, pkgInfo); err != nil {
			return err
		}
	}
	return nil
}

// directivePlan is everything the rewriter needs to know about a directive:
// its pre-mutation container, its enclosing generated handles, and its
// hygienic id.
type directivePlan struct {
	id        int
	dir       parser.Directive
	kind      parser.DirectiveKind
	pos       token.Pos
	line      int
	target    ast.Node
	container ast.Node

	// threadVar/scopeVar are the handles this directive itself introduces for
	// its own closure (parallel -> __gmp_t_k, task/taskgroup -> __gmp_ts_k).
	// enclosingThreadVar/enclosingScopeVar are the nearest handles already in
	// scope, computed on the pristine AST. Keeping them separate is what lets a
	// nested parallel/parallel for call the outer Thread's method.
	threadVar string
	scopeVar  string

	enclosingThreadVar string
	enclosingScopeVar  string

	depth int
}

// fileContext carries the per-file state of one rewrite.
type fileContext struct {
	result  *parser.ParseResult
	pkgInfo *packageInfo
	qual    types.Qualifier

	runtimeName string
	syncName    string

	parents      map[ast.Node]ast.Node
	plans        []*directivePlan
	planByTarget map[ast.Node]*directivePlan

	nextID     int
	mutexNames map[int]string
}

func (c *fileContext) mutexName(id int) string {
	return c.mutexNames[id]
}

func transformResult(result *parser.ParseResult, pkgInfo *packageInfo) error {
	if result == nil || result.File == nil || len(result.Nodes) == 0 {
		return nil
	}
	c := &fileContext{
		result:       result,
		pkgInfo:      pkgInfo,
		qual:         pkgInfo.qualifierFor(result.File),
		parents:      buildParentMap(result.File),
		planByTarget: make(map[ast.Node]*directivePlan),
		mutexNames:   make(map[int]string),
	}
	if err := c.buildPlans(); err != nil {
		return err
	}
	c.setupImports()

	if err := c.insertPointDirectives(); err != nil {
		return err
	}
	if err := c.transformNodeDirectives(); err != nil {
		return err
	}
	c.emitMutexes()
	return nil
}

// buildPlans assigns ids in source order, resolves containers on the pristine
// AST, and then computes each directive's enclosing thread/task scope. Source
// order guarantees an enclosing directive's plan (and therefore its id) exists
// before any nested directive asks for it.
func (c *fileContext) buildPlans() error {
	for _, annotated := range c.result.Nodes {
		d := annotated.Directive
		c.nextID++
		p := &directivePlan{
			id:     c.nextID,
			dir:    d,
			kind:   directiveKindOf(d),
			pos:    directivePos(d),
			line:   directiveLine(d),
			target: directiveTarget(d),
		}

		if p.target != nil {
			p.container = containerFor(c.parents, p.target)
			if p.container == nil {
				return fmt.Errorf("line %d: could not locate the statement containing directive %q", p.line, p.kind)
			}
			c.planByTarget[p.target] = p
		} else {
			p.container = directivePointContainer(d)
			if p.container == nil {
				return fmt.Errorf("line %d: could not locate the container of directive %q", p.line, p.kind)
			}
		}

		switch p.kind {
		case parser.DirParallel, parser.DirParallelFor, parser.DirParallelSections:
			p.threadVar = fmt.Sprintf("__gmp_t_%d", p.id)
		case parser.DirTask, parser.DirTaskgroup:
			p.scopeVar = fmt.Sprintf("__gmp_ts_%d", p.id)
		}

		c.plans = append(c.plans, p)
	}

	for _, p := range c.plans {
		c.computeAncestry(p)
	}
	for _, p := range c.plans {
		if planHasReduction(p) {
			c.registerMutex(p.id)
		}
	}
	return nil
}

func (c *fileContext) computeAncestry(p *directivePlan) {
	var node ast.Node
	if p.target != nil {
		node = c.parents[p.target]
	} else {
		node = p.container
	}
	for node != nil {
		if enclosing, ok := c.planByTarget[node]; ok {
			p.depth++
			switch enclosing.kind {
			case parser.DirParallel, parser.DirParallelFor, parser.DirParallelSections:
				if p.enclosingThreadVar == "" {
					p.enclosingThreadVar = enclosing.threadVar
				}
			case parser.DirTask, parser.DirTaskgroup:
				if p.enclosingScopeVar == "" {
					p.enclosingScopeVar = enclosing.scopeVar
				}
			}
		}
		node = c.parents[node]
	}
}

func (c *fileContext) registerMutex(id int) {
	if _, ok := c.mutexNames[id]; ok {
		return
	}
	c.mutexNames[id] = c.pkgInfo.newMutexName()
}

func planHasReduction(p *directivePlan) bool {
	for _, clause := range directiveClauses(p.dir) {
		if _, ok := clause.(parser.ReductionClause); ok {
			return true
		}
	}
	return false
}

// setupImports installs the dedicated hygienic aliases. A user import of the
// same path under a different name never changes what generated code refers
// to, so a standard library "runtime" or "sync" import can never collide with
// the generated calls.
func (c *fileContext) setupImports() {
	c.runtimeName = runtimeAlias
	if !hasImportUnderName(c.result.File, runtimeImportPath, runtimeAlias) {
		addImport(c.result.File, runtimeAlias, runtimeImportPath)
	}

	if len(c.mutexNames) > 0 {
		c.syncName = syncAlias
		if !hasImportUnderName(c.result.File, syncImportPath, syncAlias) {
			addImport(c.result.File, syncAlias, syncImportPath)
		}
	}
}

func (c *fileContext) emitMutexes() {
	if len(c.mutexNames) == 0 {
		return
	}
	ids := make([]int, 0, len(c.mutexNames))
	for id := range c.mutexNames {
		ids = append(ids, id)
	}
	sort.Ints(ids)
	for _, id := range ids {
		addPackageMutex(c.result.File, c.mutexNames[id], c.syncName)
	}
}

// insertPointDirectives splices barrier/taskwait calls into their pre-resolved
// containers before any node directive rewrites the tree. Inserting in source
// order, and matching by source position, keeps repeated insertions in the
// same order the user wrote them (including two points with no statement
// between them).
func (c *fileContext) insertPointDirectives() error {
	var points []*directivePlan
	for _, p := range c.plans {
		if p.kind == parser.DirBarrier || p.kind == parser.DirTaskwait {
			points = append(points, p)
		}
	}
	sort.SliceStable(points, func(i, j int) bool { return points[i].pos < points[j].pos })

	for _, p := range points {
		call, err := c.pointCall(p)
		if err != nil {
			return err
		}
		if !insertCallAtContainer(p.container, p.pos, call) {
			return fmt.Errorf("line %d: could not insert %q at its position", p.line, p.kind)
		}
	}
	return nil
}

func (c *fileContext) pointCall(p *directivePlan) (ast.Stmt, error) {
	switch p.kind {
	case parser.DirBarrier:
		if p.enclosingThreadVar == "" {
			return nil, fmt.Errorf("line %d: barrier must appear inside a //gompher parallel region", p.line)
		}
		return methodStmt(ident(p.enclosingThreadVar), "Barrier"), nil
	case parser.DirTaskwait:
		return methodStmt(c.taskReceiver(p), "Taskwait"), nil
	}
	return nil, fmt.Errorf("line %d: %q is not a point directive", p.line, p.kind)
}

// transformNodeDirectives rewrites every non-point, non-section directive
// bottom-up: deepest (innermost) first, so an enclosing directive always sees
// its body already transformed.
func (c *fileContext) transformNodeDirectives() error {
	var nodes []*directivePlan
	for _, p := range c.plans {
		switch p.kind {
		case parser.DirBarrier, parser.DirTaskwait, parser.DirSection:
			continue
		}
		nodes = append(nodes, p)
	}
	sort.SliceStable(nodes, func(i, j int) bool {
		if nodes[i].depth != nodes[j].depth {
			return nodes[i].depth > nodes[j].depth
		}
		return nodes[i].pos > nodes[j].pos
	})

	for _, p := range nodes {
		if err := c.transformNode(p); err != nil {
			return err
		}
	}
	return nil
}

func (c *fileContext) transformNode(p *directivePlan) error {
	switch p.kind {
	case parser.DirParallel:
		return c.transformParallel(p)
	case parser.DirFor:
		return c.transformFor(p)
	case parser.DirParallelFor:
		return c.transformParallelFor(p)
	case parser.DirSections:
		return c.transformSections(p, false)
	case parser.DirParallelSections:
		return c.transformSections(p, true)
	case parser.DirSingle:
		return c.transformSingle(p)
	case parser.DirMaster:
		return c.transformMaster(p)
	case parser.DirCritical:
		return c.transformCritical(p)
	case parser.DirAtomic:
		return c.transformAtomic(p)
	case parser.DirTask:
		return c.transformTask(p)
	case parser.DirTaskgroup:
		return c.transformTaskgroup(p)
	case parser.DirTaskloop:
		return c.transformTaskloop(p)
	}
	return fmt.Errorf("line %d: unsupported directive %q", p.line, p.kind)
}

// replacePlan substitutes p.target with repl inside its pre-resolved
// container.
func (c *fileContext) replacePlan(p *directivePlan, repl ...ast.Stmt) error {
	if p.target == nil {
		return fmt.Errorf("line %d: directive has no target", p.line)
	}
	if !replaceInContainer(p.container, p.target, repl) {
		return fmt.Errorf("line %d: could not rewrite the %q target in its container", p.line, p.kind)
	}
	return nil
}

// replacePlanWithBlock wraps repl in one block and substitutes it. Wrapping is
// always safe and preserves the scope of synthesized captures.
func (c *fileContext) replacePlanWithBlock(p *directivePlan, repl []ast.Stmt) error {
	return c.replacePlan(p, &ast.BlockStmt{List: repl})
}

// taskReceiver is the receiver used by task/taskwait/taskgroup/taskloop:
// the nearest task scope, else the nearest thread, else a nil TaskScope (all
// of whose methods are nil-safe).
func (c *fileContext) taskReceiver(p *directivePlan) ast.Expr {
	if p.enclosingScopeVar != "" {
		return ident(p.enclosingScopeVar)
	}
	if p.enclosingThreadVar != "" {
		return ident(p.enclosingThreadVar)
	}
	return buildNilTaskScope(c.runtimeName)
}
