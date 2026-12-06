package transformer

import (
	"fmt"
	"go/ast"

	"github.com/gomphermp/gomphermp/internal/parser"
)

// transformSections rewrites //gompher sections (parallelSections=false) or
// //gompher parallel sections (parallelSections=true).
func (c *fileContext) transformSections(p *directivePlan, parallelSections bool) error {
	var outer *ast.BlockStmt
	switch d := p.dir.(type) {
	case parser.SectionsDirective:
		outer, _ = d.Node.(*ast.BlockStmt)
	case parser.ParallelSectionsDirective:
		outer, _ = d.Node.(*ast.BlockStmt)
	}
	if outer == nil {
		return fmt.Errorf("line %d: sections directive requires a block", p.line)
	}
	if !parallelSections && p.enclosingThreadVar == "" {
		return fmt.Errorf("line %d: //gompher sections must appear inside a //gompher parallel region", p.line)
	}

	blocks := c.sectionBlocks(p, outer)
	if len(blocks) == 0 {
		return fmt.Errorf("line %d: sections directive has no section blocks", p.line)
	}

	data, err := c.gatherDataClauses(p)
	if err != nil {
		return fmt.Errorf("line %d: %w", p.line, err)
	}

	closures := make([]ast.Expr, len(blocks))
	for i, block := range blocks {
		stmts := data.regionDecls(true)
		stmts = append(stmts, block.List...)
		stmts = append(stmts, data.combines(c.mutexName(p.id))...)
		if i == len(blocks)-1 {
			stmts = append(stmts, data.lastprivateWriteback(nil)...)
		} else {
			stmts = append(stmts, data.lastprivateBlankUses()...)
		}
		closures[i] = buildClosure(&ast.BlockStmt{List: stmts})
	}

	hasReduction := len(data.reductions) > 0
	prefix := data.captures()

	if parallelSections {
		sectionArgs := append([]ast.Expr{boolLit(false)}, closures...)
		threadStmts := []ast.Stmt{methodStmt(ident(p.threadVar), "Sections", sectionArgs...)}
		threadClosure := buildClosureWithParams(
			&ast.BlockStmt{List: threadStmts},
			ident(p.threadVar), buildThreadType(c.runtimeName),
		)

		numThreads := ast.Expr(intLit(0))
		if nt, ok := findNumThreads(directiveClauses(p.dir)); ok {
			numThreads = conversion(ident("int"), nt.Expr)
		}

		var call ast.Expr
		if ifClause, ok := findIf(directiveClauses(p.dir)); ok {
			if p.enclosingThreadVar != "" {
				call = methodCall(ident(p.enclosingThreadVar), "ParallelIf", ifClause.Expr, numThreads, threadClosure)
			} else {
				call = buildRuntimeCallExpr(c.runtimeName, "ParallelIf", ifClause.Expr, numThreads, threadClosure)
			}
		} else if p.enclosingThreadVar != "" {
			call = methodCall(ident(p.enclosingThreadVar), "Parallel", numThreads, threadClosure)
		} else {
			call = buildRuntimeCallExpr(c.runtimeName, "Parallel", numThreads, threadClosure)
		}

		stmts := append(prefix, exprStmt(call))
		return c.replacePlanWithBlock(p, stmts)
	}

	// Bare sections: the enclosing parallel already provides the team.
	userNowait := hasNowait(directiveClauses(p.dir))
	nowaitArg := userNowait || hasReduction
	sectionArgs := append([]ast.Expr{boolLit(nowaitArg)}, closures...)
	stmts := append(prefix, methodStmt(ident(p.enclosingThreadVar), "Sections", sectionArgs...))
	if hasReduction && !userNowait {
		stmts = append(stmts, methodStmt(ident(p.enclosingThreadVar), "Barrier"))
	}
	return c.replacePlanWithBlock(p, stmts)
}

// sectionBlocks returns, in source order, the section block statements of
// outer that the parser recognised as //gompher section targets.
func (c *fileContext) sectionBlocks(p *directivePlan, outer *ast.BlockStmt) []*ast.BlockStmt {
	sectionTargets := make(map[*ast.BlockStmt]bool)
	for _, plan := range c.plans {
		if plan.kind == parser.DirSection {
			if block, ok := plan.target.(*ast.BlockStmt); ok {
				sectionTargets[block] = true
			}
		}
	}
	var blocks []*ast.BlockStmt
	for _, stmt := range outer.List {
		block, ok := stmt.(*ast.BlockStmt)
		if !ok {
			continue
		}
		if sectionTargets[block] {
			blocks = append(blocks, block)
		}
	}
	return blocks
}
