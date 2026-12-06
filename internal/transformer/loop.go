package transformer

import (
	"fmt"
	"go/ast"
	"go/token"

	"github.com/gomphermp/gomphermp/internal/parser"
)

// scheduleArgs renders the schedule constant and int chunk argument of a loop
// directive. A missing chunk is passed as 0 so the runtime applies its default.
func (c *fileContext) scheduleArgs(clauses []parser.Clause) (ast.Expr, ast.Expr) {
	name := "ScheduleStatic"
	chunk := ast.Expr(intLit(0))
	if s, ok := findSchedule(clauses); ok {
		switch s.Kind {
		case "dynamic":
			name = "ScheduleDynamic"
		case "guided":
			name = "ScheduleGuided"
		default:
			name = "ScheduleStatic"
		}
		if s.ChunkExpr != nil {
			chunk = conversion(ident("int"), s.ChunkExpr)
		}
	}
	return buildRuntimeExpr(c.runtimeName, name), chunk
}

// buildLoopChunk builds the per-chunk callback
//
//	func(start, end int) {
//	    <private/firstprivate/lastprivate declarations>
//	    for iter := start; iter < end; iter++ { <bindings>; <body> }
//	    [<reduction combines>]
//	    if end == count { <lastprivate write-back> }
//	}
//
// reductionsPerChunk selects whether reduction accumulators live in this
// callback (taskloop, where every chunk is a separate task) or in the enclosing
// per-thread scope (for, where every thread accumulates across all its chunks).
func (c *fileContext) buildLoopChunk(p *directivePlan, n *normalizedLoop, data *dataClauses, reductionsPerChunk bool) *ast.FuncLit {
	iterBody := append([]ast.Stmt{}, n.bind...)
	iterBody = append(iterBody, n.body.List...)

	inner := &ast.ForStmt{
		Init: assignOne(token.DEFINE, ident(n.iterName), ident(n.startName)),
		Cond: binary(ident(n.iterName), token.LSS, ident(n.endName)),
		Post: &ast.IncDecStmt{X: ident(n.iterName), Tok: token.INC},
		Body: &ast.BlockStmt{List: iterBody},
	}

	stmts := data.chunkDecls(reductionsPerChunk)
	stmts = append(stmts, inner)
	if reductionsPerChunk {
		stmts = append(stmts, data.combines(c.mutexName(p.id))...)
	}

	guard := binary(ident(n.endName), token.EQL, ident(n.countName))
	stmts = append(stmts, data.lastprivateWriteback(guard)...)

	return buildClosureWithParams(
		&ast.BlockStmt{List: stmts},
		ident(n.startName), ident("int"),
		ident(n.endName), ident("int"),
	)
}

// transformFor rewrites a worksharing //gompher for inside a parallel region.
func (c *fileContext) transformFor(p *directivePlan) error {
	d, ok := p.dir.(parser.ForDirective)
	if !ok {
		return fmt.Errorf("line %d: expected for directive", p.line)
	}
	if p.enclosingThreadVar == "" {
		return fmt.Errorf("line %d: //gompher for must appear inside a //gompher parallel region", p.line)
	}

	n, err := c.normalizeLoop(p, d.Target)
	if err != nil {
		return err
	}
	data, err := c.gatherDataClauses(p)
	if err != nil {
		return fmt.Errorf("line %d: %w", p.line, err)
	}

	userNowait := hasNowait(d.Clauses)
	hasReduction := len(data.reductions) > 0
	nowaitArg := userNowait
	if hasReduction {
		// Force the runtime barrier off, combine under the directive mutex, then
		// barrier explicitly unless the user asked for nowait. This removes the
		// bare-for reduction race completely.
		nowaitArg = true
	}

	sched, chunk := c.scheduleArgs(d.Clauses)
	chunkClosure := c.buildLoopChunk(p, n, data, false)

	stmts := data.captures()
	stmts = append(stmts, n.hoists...)
	if hasReduction {
		stmts = append(stmts, data.reductionAccumulators()...)
	}
	stmts = append(stmts, methodStmt(ident(p.enclosingThreadVar), "For",
		n.count, sched, chunk, boolLit(nowaitArg), chunkClosure))
	stmts = append(stmts, data.combines(c.mutexName(p.id))...)
	if hasReduction && !userNowait {
		stmts = append(stmts, methodStmt(ident(p.enclosingThreadVar), "Barrier"))
	}

	return c.replacePlanWithBlock(p, stmts)
}

// transformParallelFor rewrites the combined //gompher parallel for construct.
func (c *fileContext) transformParallelFor(p *directivePlan) error {
	d, ok := p.dir.(parser.ParallelForDirective)
	if !ok {
		return fmt.Errorf("line %d: expected parallel for directive", p.line)
	}

	n, err := c.normalizeLoop(p, d.Target)
	if err != nil {
		return err
	}
	data, err := c.gatherDataClauses(p)
	if err != nil {
		return fmt.Errorf("line %d: %w", p.line, err)
	}

	sched, chunk := c.scheduleArgs(d.Clauses)
	// Accumulators live once per thread, outside the per-chunk callback, so a
	// thread's dynamic/guided chunks all fold into the same partial.
	chunkClosure := c.buildLoopChunk(p, n, data, false)

	threadStmts := data.reductionAccumulators()
	threadStmts = append(threadStmts, methodStmt(ident(p.threadVar), "For",
		n.count, sched, chunk, boolLit(false), chunkClosure))
	threadStmts = append(threadStmts, data.combines(c.mutexName(p.id))...)
	threadClosure := buildClosureWithParams(
		&ast.BlockStmt{List: threadStmts},
		ident(p.threadVar), buildThreadType(c.runtimeName),
	)

	numThreads := ast.Expr(intLit(0))
	if nt, ok := findNumThreads(d.Clauses); ok {
		numThreads = conversion(ident("int"), nt.Expr)
	}

	var call ast.Expr
	if ifClause, ok := findIf(d.Clauses); ok {
		if p.enclosingThreadVar != "" {
			call = methodCall(ident(p.enclosingThreadVar), "ParallelIf", ifClause.Expr, numThreads, threadClosure)
		} else {
			call = buildRuntimeCallExpr(c.runtimeName, "ParallelIf", ifClause.Expr, numThreads, threadClosure)
		}
	} else {
		if p.enclosingThreadVar != "" {
			call = methodCall(ident(p.enclosingThreadVar), "Parallel", numThreads, threadClosure)
		} else {
			call = buildRuntimeCallExpr(c.runtimeName, "Parallel", numThreads, threadClosure)
		}
	}

	stmts := data.captures()
	stmts = append(stmts, n.hoists...)
	stmts = append(stmts, exprStmt(call))
	return c.replacePlanWithBlock(p, stmts)
}
