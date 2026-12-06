package transformer

import (
	"fmt"
	"go/ast"

	"github.com/gomphermp/gomphermp/internal/parser"
)

// transformParallel rewrites //gompher parallel into a call that provisions a
// team. Top-level regions call the package function; a nested region calls the
// enclosing Thread's method (the runtime then serializes nested parallelism).
func (c *fileContext) transformParallel(p *directivePlan) error {
	d, ok := p.dir.(parser.ParallelDirective)
	if !ok {
		return fmt.Errorf("line %d: expected parallel directive", p.line)
	}
	body, ok := d.Node.(*ast.BlockStmt)
	if !ok {
		return fmt.Errorf("line %d: parallel requires a block, got %T", p.line, d.Node)
	}

	data, err := c.gatherDataClauses(p)
	if err != nil {
		return fmt.Errorf("line %d: %w", p.line, err)
	}

	stmts := data.regionDecls(true)
	stmts = append(stmts, body.List...)
	stmts = append(stmts, data.combines(c.mutexName(p.id))...)
	closure := buildClosureWithParams(
		&ast.BlockStmt{List: stmts},
		ident(p.threadVar), buildThreadType(c.runtimeName),
	)

	numThreads := ast.Expr(intLit(0))
	if nt, ok := findNumThreads(d.Clauses); ok {
		numThreads = conversion(ident("int"), nt.Expr)
	}

	var call ast.Expr
	if ifClause, ok := findIf(d.Clauses); ok {
		if p.enclosingThreadVar != "" {
			call = methodCall(ident(p.enclosingThreadVar), "ParallelIf", ifClause.Expr, numThreads, closure)
		} else {
			call = buildRuntimeCallExpr(c.runtimeName, "ParallelIf", ifClause.Expr, numThreads, closure)
		}
	} else {
		if p.enclosingThreadVar != "" {
			call = methodCall(ident(p.enclosingThreadVar), "Parallel", numThreads, closure)
		} else {
			call = buildRuntimeCallExpr(c.runtimeName, "Parallel", numThreads, closure)
		}
	}

	repl := append(data.captures(), exprStmt(call))
	return c.replacePlanWithBlock(p, repl)
}
